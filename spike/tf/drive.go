package tf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// crossChargeCents is the denied reserve. It is not a ceiling.
const crossChargeCents int64 = 1

var slugRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Exec runs one argv. The first element is the program.
type Exec func(ctx context.Context, argv []string) ([]byte, error)

// Execute renders the chart and installs it. Plan must already have passed.
// A render that still contains the placeholder registry does not install.
func Execute(ctx context.Context, in Inputs, run Exec) error {
	plan, err := Plan(in)
	if err != nil {
		return err
	}
	if run == nil {
		return fmt.Errorf("installer is missing")
	}
	rendered, err := run(ctx, plan.Template)
	if err != nil {
		return fmt.Errorf("helm template: %s", clip(string(rendered), 200))
	}
	if bytes.Contains(rendered, []byte("ghcr.io/acme")) {
		return fmt.Errorf("rendered chart contains ghcr.io/acme")
	}
	installed, err := run(ctx, plan.Install)
	if err != nil {
		return fmt.Errorf("helm install: %s", clip(string(installed), 200))
	}
	return nil
}

// Drive registers both factories, rejects a raised ceiling, requires two
// draft pull responses, then runs the isolation checks.
func Drive(ctx context.Context, in Inputs, client *http.Client) (int, string) {
	plan, err := Plan(in)
	if err != nil {
		return 1, err.Error()
	}
	if client == nil {
		return 1, "api client is missing\n"
	}
	d := &runner{
		ctx:    ctx,
		client: client,
		in:     in,
		plan:   plan,
		redact: []string{in.AdminKey, in.KeyA, in.KeyB, in.GitHubToken},
	}
	if err := d.register(); err != nil {
		return 1, d.fail(err)
	}
	opens, err := d.openBoth()
	if err != nil {
		return 1, d.fail(err)
	}
	urls, err := d.drafts()
	if err != nil {
		return 1, d.fail(err)
	}
	var b strings.Builder
	for _, u := range urls {
		fmt.Fprintf(&b, "draft %s\n", u)
	}
	if err := d.isolate(opens); err != nil {
		fmt.Fprintf(&b, "tf live FAIL %s\n", err.Error())
		return 1, b.String()
	}
	b.WriteString("tf live PASS\n")
	return 0, b.String()
}

type runner struct {
	ctx    context.Context
	client *http.Client
	in     Inputs
	plan   layout
	redact []string
}

type opened struct {
	factory    Factory
	key        string
	invocation string
	task       string
}

func (d *runner) fail(err error) string {
	return err.Error() + "\n"
}

func (d *runner) register() error {
	for _, f := range []Factory{d.plan.A, d.plan.B} {
		body, err := json.Marshal(map[string]any{
			"generation": 0,
			"files":      filesJSON(f.Files),
		})
		if err != nil {
			return err
		}
		status, got, err := d.call(http.MethodPut, d.api("/api/v1/factory/"+url.PathEscape(f.Name)+"/definition"), d.in.AdminKey, body)
		var pushed struct {
			Valid bool `json:"valid"`
		}
		if err == nil {
			err = json.Unmarshal(got, &pushed)
		}
		if err != nil || status < 200 || status >= 300 || !pushed.Valid {
			return fmt.Errorf("%s: register status %d", f.Name, status)
		}
	}
	return nil
}

func filesJSON(files []File) []map[string]string {
	out := make([]map[string]string, 0, len(files))
	for _, f := range files {
		out = append(out, map[string]string{"path": f.Path, "content": f.Content})
	}
	return out
}

func (d *runner) openBoth() ([]opened, error) {
	var out []opened
	for _, side := range []struct {
		f   Factory
		key string
	}{
		{d.plan.A, d.in.KeyA},
		{d.plan.B, d.in.KeyB},
	} {
		op, err := d.openOne(side.f, side.key)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, nil
}

func (d *runner) openOne(f Factory, key string) (opened, error) {
	owner, name, err := splitRepo(f.Repo)
	if err != nil {
		return opened{}, err
	}
	invBody, err := json.Marshal(map[string]any{
		"intent":              "new",
		"priority":            "interactive",
		"sourceOccurrenceKey": "tf-" + f.Name,
		"target":              map[string]string{"repository": owner + "/" + name},
	})
	if err != nil {
		return opened{}, err
	}
	status, got, err := d.call(http.MethodPost, d.api("/api/v1/factory/"+url.PathEscape(f.Name)+"/invocations"), key, invBody)
	if err != nil || status < 200 || status >= 300 {
		return opened{}, fmt.Errorf("%s: invocation was not accepted", f.Name)
	}
	var receipt struct {
		InvocationID string `json:"invocationId"`
	}
	if err := json.Unmarshal(got, &receipt); err != nil || receipt.InvocationID == "" {
		return opened{}, fmt.Errorf("%s: invocation id is missing", f.Name)
	}
	probe, err := treeBody(f, f.Ceiling+1)
	if err != nil {
		return opened{}, err
	}
	path := d.api("/api/v1/factory/" + url.PathEscape(f.Name) + "/invocations/" + url.PathEscape(receipt.InvocationID) + "/native-tree")
	status, got, _ = d.call(http.MethodPost, path, key, probe)
	if status == 0 {
		return opened{}, fmt.Errorf("%s: ceiling probe skipped", f.Name)
	}
	if (status >= 200 && status < 300) || bytes.Contains(got, []byte(`"rootTaskId"`)) {
		return opened{}, fmt.Errorf("%s: request ceiling %d above definition %d was accepted", f.Name, f.Ceiling+1, f.Ceiling)
	}
	exact, err := treeBody(f, f.Ceiling)
	if err != nil {
		return opened{}, err
	}
	status, got, err = d.call(http.MethodPost, path, key, exact)
	if err != nil || status < 200 || status >= 300 || !bytes.Contains(got, []byte(`"rootTaskId"`)) {
		return opened{}, fmt.Errorf("%s: open at the definition ceiling failed", f.Name)
	}
	var openedBody struct {
		RootTaskID string `json:"rootTaskId"`
	}
	if err := json.Unmarshal(got, &openedBody); err != nil || openedBody.RootTaskID == "" {
		return opened{}, fmt.Errorf("%s: root task is missing", f.Name)
	}
	return opened{factory: f, key: key, invocation: receipt.InvocationID, task: openedBody.RootTaskID}, nil
}

func treeBody(f Factory, ceiling int64) ([]byte, error) {
	if ceiling < 1 {
		return nil, fmt.Errorf("%s: ceiling is missing", f.Name)
	}
	if len(f.Personas) == 0 || f.MaxDepth < 1 || f.AbsDepth < 1 {
		return nil, fmt.Errorf("%s: native tree is missing", f.Name)
	}
	personas := make([]map[string]any, 0, len(f.Personas))
	for _, persona := range f.Personas {
		files := make([]map[string]string, 0, len(persona.Files))
		for _, file := range persona.Files {
			// Pins only. Role bytes stay out of the open body.
			files = append(files, map[string]string{
				"name": file.Name, "sha256": file.SHA256, "gitBlob": file.GitBlob,
			})
		}
		personas = append(personas, map[string]any{
			"name": persona.Name, "reportsTo": persona.ReportsTo,
			"spawnableBy": persona.SpawnableBy, "role": persona.Role, "files": files,
		})
	}
	return json.Marshal(map[string]any{
		"personas":              personas,
		"maxDepth":              f.MaxDepth,
		"absoluteMaxDepth":      f.AbsDepth,
		"allowAncestorShortcut": false,
		"delegation":            "direct_manager",
		"synthetic":             true,
		"nativeHierarchy":       true,
		"ceilingCents":          ceiling,
		"sourceCommit":          f.Commit,
		"rosterSha256":          f.RosterSHA,
		"rosterGitBlob":         f.RosterBlob,
		"bundleMode":            "role_files",
		"publish": map[string]string{
			"issueKey":  f.IssueKey,
			"refPrefix": f.RefPrefix,
		},
	})
}

type pullItem struct {
	URL   string `json:"html_url"`
	Draft *bool  `json:"draft"`
	State string `json:"state"`
	Head  struct {
		Ref string `json:"ref"`
	} `json:"head"`
}

func (d *runner) drafts() ([]string, error) {
	var urls []string
	for _, f := range []Factory{d.plan.A, d.plan.B} {
		u, err := d.oneDraft(f)
		if err != nil {
			return nil, err
		}
		urls = append(urls, u)
	}
	return urls, nil
}

func (d *runner) oneDraft(f Factory) (string, error) {
	owner, name, err := splitRepo(f.Repo)
	if err != nil {
		return "", fmt.Errorf("%s: %w", f.Name, err)
	}
	raw := strings.TrimRight(strings.TrimSpace(d.in.GitHubAPI), "/") + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/pulls?state=open"
	status, got, err := d.call(http.MethodGet, raw, d.in.GitHubToken, nil)
	if err != nil || status < 200 || status >= 300 {
		return "", fmt.Errorf("%s: pull list failed", f.Name)
	}
	var pulls []pullItem
	if err := json.Unmarshal(got, &pulls); err != nil {
		return "", fmt.Errorf("%s: pull response is not a list", f.Name)
	}
	var match *pullItem
	for i := range pulls {
		if !strings.HasPrefix(pulls[i].Head.Ref, f.RefPrefix) {
			continue
		}
		if match != nil {
			return "", fmt.Errorf("%s: more than one pull matches %s", f.Name, f.RefPrefix)
		}
		match = &pulls[i]
	}
	if match == nil || match.URL == "" {
		return "", fmt.Errorf("%s: pull response has no url", f.Name)
	}
	if match.Draft == nil || !*match.Draft || strings.EqualFold(match.State, "merged") {
		return "", fmt.Errorf("%s: pull response is not a draft url=%s", f.Name, match.URL)
	}
	return match.URL, nil
}

func (d *runner) isolate(opens []opened) error {
	byName := map[string]opened{}
	for _, op := range opens {
		if op.key == "" || op.key == d.in.AdminKey {
			return fmt.Errorf("%s: isolation actor is the admin key", op.factory.Name)
		}
		byName[op.factory.Name] = op
	}
	if err := d.crossRead(byName[d.plan.A.Name], byName[d.plan.B.Name]); err != nil {
		return err
	}
	if err := d.crossRead(byName[d.plan.B.Name], byName[d.plan.A.Name]); err != nil {
		return err
	}
	if err := d.crossSpend(byName[d.plan.A.Name], byName[d.plan.B.Name]); err != nil {
		return err
	}
	return d.crossSpend(byName[d.plan.B.Name], byName[d.plan.A.Name])
}

func (d *runner) crossRead(from, other opened) error {
	runID, err := d.runID(other)
	if err != nil {
		return fmt.Errorf("run %s->%s FAIL skipped", from.factory.Name, other.factory.Name)
	}
	if err := d.empty404("run "+from.factory.Name+"->"+other.factory.Name, d.api("/api/v1/agent/runs/"+url.PathEscape(runID)), from.key); err != nil {
		return err
	}
	role := d.api("/api/v1/factory/" + url.PathEscape(other.factory.Name) + "/native-tasks/" + url.PathEscape(other.task))
	if err := d.empty404("role "+from.factory.Name+"->"+other.factory.Name, role, from.key); err != nil {
		return err
	}
	secret := d.api("/api/v1/factory/" + url.PathEscape(other.factory.Name) + "/tasks/" + url.PathEscape(other.task))
	return d.empty404("secret "+from.factory.Name+"->"+other.factory.Name, secret, from.key)
}

func (d *runner) runID(other opened) (string, error) {
	q := url.Values{}
	q.Set("factory_id", other.factory.Name)
	status, got, err := d.call(http.MethodGet, d.api("/api/v1/agent/runs?"+q.Encode()), d.in.AdminKey, nil)
	if err != nil || status < 200 || status >= 300 {
		return "", fmt.Errorf("list")
	}
	var runs []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(got, &runs); err != nil {
		return "", err
	}
	if len(runs) == 0 || strings.TrimSpace(runs[0].ID) == "" {
		return "", fmt.Errorf("none")
	}
	return runs[0].ID, nil
}

func (d *runner) empty404(label, rawURL, key string) error {
	if key == "" || key == d.in.AdminKey {
		return fmt.Errorf("%s FAIL actor is the admin key", label)
	}
	status, got, err := d.call(http.MethodGet, rawURL, key, nil)
	if err != nil && status == 0 {
		return fmt.Errorf("%s FAIL skipped", label)
	}
	if status != http.StatusNotFound || len(bytes.TrimSpace(got)) != 0 {
		return fmt.Errorf("%s FAIL status %d", label, status)
	}
	return nil
}

type budgetRow struct {
	Ceiling  *int64 `json:"ceilingCents"`
	Spent    *int64 `json:"spentCents"`
	Reserved *int64 `json:"reservedCents"`
}

func (d *runner) crossSpend(from, other opened) error {
	before, err := d.budget(other)
	if err != nil {
		return fmt.Errorf("spend %s->%s FAIL %s", from.factory.Name, other.factory.Name, err.Error())
	}
	body, err := json.Marshal(map[string]any{
		"idempotencyKey": "tf-cross-" + from.factory.Name,
		"cents":          crossChargeCents,
	})
	if err != nil {
		return err
	}
	path := d.api("/api/v1/factory/" + url.PathEscape(other.factory.Name) + "/invocations/" + url.PathEscape(other.invocation) + "/budget/reserve")
	status, _, callErr := d.call(http.MethodPost, path, from.key, body)
	if from.key == d.in.AdminKey {
		return fmt.Errorf("spend %s->%s FAIL actor is the admin key", from.factory.Name, other.factory.Name)
	}
	if callErr == nil && status >= 200 && status < 300 {
		return fmt.Errorf("spend %s->%s FAIL reserve was accepted", from.factory.Name, other.factory.Name)
	}
	if status == 0 {
		return fmt.Errorf("spend %s->%s FAIL skipped", from.factory.Name, other.factory.Name)
	}
	after, err := d.budget(other)
	if err != nil {
		return fmt.Errorf("spend %s->%s FAIL skipped", from.factory.Name, other.factory.Name)
	}
	if *before.Spent != *after.Spent || *before.Reserved != *after.Reserved {
		return fmt.Errorf("spend %s->%s FAIL factory_budgets changed", from.factory.Name, other.factory.Name)
	}
	return nil
}

func (d *runner) budget(other opened) (budgetRow, error) {
	status, got, err := d.call(http.MethodGet, d.api("/api/v1/factory/"+url.PathEscape(other.factory.Name)+"/budget"), d.in.AdminKey, nil)
	if err != nil || status < 200 || status >= 300 {
		return budgetRow{}, fmt.Errorf("read")
	}
	var row budgetRow
	if err := json.Unmarshal(got, &row); err != nil || row.Ceiling == nil || row.Spent == nil || row.Reserved == nil {
		return budgetRow{}, fmt.Errorf("incomplete")
	}
	if *row.Ceiling != other.factory.Ceiling {
		return budgetRow{}, fmt.Errorf("cap is not the definition ceiling")
	}
	return row, nil
}

func (d *runner) call(method, rawURL, key string, body []byte) (int, []byte, error) {
	return doJSON(d.ctx, d.client, method, rawURL, key, body, d.redact)
}

func (d *runner) api(path string) string {
	return strings.TrimRight(strings.TrimSpace(d.in.API), "/") + path
}

func splitRepo(repo string) (string, string, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !slugRE.MatchString(owner) || !slugRE.MatchString(name) {
		return "", "", fmt.Errorf("repo %q is not owner/name", repo)
	}
	return owner, name, nil
}

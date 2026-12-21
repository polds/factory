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
	"time"

	"github.com/polds/factory/internal/api"
)

// crossChargeCents is the denied reserve. It is not a ceiling.
const crossChargeCents int64 = 1

var slugRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

func acmePlaceholder(rendered []byte) string {
	for _, mark := range []string{"ghcr.io/acme", "factory.acme.internal", "acme-factory", "login.acme.com"} {
		if bytes.Contains(rendered, []byte(mark)) {
			return mark
		}
	}
	return ""
}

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
	if placeholder := acmePlaceholder(rendered); placeholder != "" {
		return fmt.Errorf("rendered chart contains %s", placeholder)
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
	if err := d.activate(opens); err != nil {
		return 1, d.fail(err)
	}
	urls, err := d.waitDrafts()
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
	if err := d.spendWithinCap(opens); err != nil {
		fmt.Fprintf(&b, "tf live FAIL %s\n", err.Error())
		return 1, b.String()
	}
	if _, err := d.drafts(); err != nil {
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
			"generation": 1,
			"files":      filesJSON(f.Files),
		})
		if err != nil {
			return err
		}
		status, got, err := d.call(http.MethodPut, d.api("/api/v1/factory/"+url.PathEscape(f.Name)+"/definition"), d.in.AdminKey, body)
		var pushed struct {
			Valid     bool  `json:"valid"`
			Published int64 `json:"published_generation"`
		}
		if err == nil {
			err = json.Unmarshal(got, &pushed)
		}
		if err != nil || status < 200 || status >= 300 || !pushed.Valid || pushed.Published < 1 {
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
	// D5: factoryd still maps the cap rejection to 500 internal error.
	// 400 and 422 are accepted for the later distinct mapping.
	if !ceilingRejected(status, got) {
		return opened{}, fmt.Errorf("%s: ceiling probe was not the factory rejection", f.Name)
	}
	queued, err := d.treeQueued(f.Name, receipt.InvocationID)
	if err != nil {
		return opened{}, fmt.Errorf("%s: ceiling probe queue check failed", f.Name)
	}
	if queued {
		return opened{}, fmt.Errorf("%s: request ceiling %d above definition %d was queued", f.Name, f.Ceiling+1, f.Ceiling)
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
	if len(f.Tree.Personas) == 0 || !f.Tree.NativeHierarchy {
		return nil, fmt.Errorf("%s: native tree is missing", f.Name)
	}
	personas := make([]api.NativePersona, len(f.Tree.Personas))
	for i, persona := range f.Tree.Personas {
		files := make([]api.NativeRoleFile, len(persona.Files))
		for j, file := range persona.Files {
			files[j] = api.NativeRoleFile{
				Name: file.Name, SHA256: file.SHA256, GitBlob: file.GitBlob,
				Bytes: append([]byte{}, file.Bytes...),
			}
		}
		personas[i] = api.NativePersona{
			Name: persona.Name, ReportsTo: persona.ReportsTo,
			SpawnableBy: append([]string{}, persona.SpawnableBy...),
			Role:        persona.Role, SourceReportsTo: persona.SourceReportsTo, Files: files,
		}
	}
	return json.Marshal(api.NativeTreeRequest{
		Personas: personas, MaxDepth: f.Tree.MaxDepth, AbsoluteMaxDepth: f.Tree.AbsoluteMaxDepth,
		AllowAncestorShortcut: f.Tree.AllowAncestorShortcut, Delegation: f.Tree.Delegation,
		Synthetic: f.Tree.Synthetic, NativeHierarchy: f.Tree.NativeHierarchy,
		CeilingCents: ceiling, Slots: len(personas), MaxLive: len(personas), Stage: "planning",
		SourceCommit: f.Tree.SourceCommit, RosterSHA256: f.Tree.RosterSHA256,
		RosterGitBlob: f.Tree.RosterGitBlob, BundleMode: f.Tree.BundleMode,
		Publish: &api.NativePublishRequest{IssueKey: f.IssueKey, RefPrefix: f.RefPrefix},
	})
}

func ceilingRejected(status int, body []byte) bool {
	if status == http.StatusBadRequest || status == http.StatusUnprocessableEntity {
		return true
	}
	if status != http.StatusInternalServerError {
		return false
	}
	var problem struct {
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &problem); err != nil {
		return false
	}
	return problem.Status == http.StatusInternalServerError && problem.Detail == "internal error"
}

func (d *runner) treeQueued(factory, invocation string) (bool, error) {
	status, got, err := d.call(http.MethodGet, d.api("/api/v1/factory/"+url.PathEscape(factory)+"/native-trees"), d.in.AdminKey, nil)
	if err != nil || status != http.StatusOK {
		return false, fmt.Errorf("native trees")
	}
	var trees []api.NativeTreeView
	if err := json.Unmarshal(got, &trees); err != nil {
		return false, err
	}
	for _, tree := range trees {
		if tree.InvocationID == invocation {
			return true, nil
		}
	}
	return false, nil
}

func (d *runner) activate(opens []opened) error {
	for _, op := range opens {
		path := d.api("/api/v1/factory/" + url.PathEscape(op.factory.Name) + "/native-tasks/" + url.PathEscape(op.task) + "/activate")
		status, _, err := d.call(http.MethodPost, path, op.key, []byte(`{}`))
		if err != nil || status < 200 || status >= 300 {
			return fmt.Errorf("%s: activate failed", op.factory.Name)
		}
	}
	return nil
}

func (d *runner) waitDrafts() ([]string, error) {
	wait, err := waitDuration(d.in.DraftWait)
	if err != nil {
		return nil, fmt.Errorf("draft wait missing")
	}
	deadline := time.Now().Add(wait)
	for {
		urls, err := d.drafts()
		if err == nil {
			return urls, nil
		}
		if !strings.Contains(err.Error(), "pull response has no url") {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("draft wait timed out")
		}
		time.Sleep(50 * time.Millisecond)
	}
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
	pulls, err := d.listPulls(owner, name)
	if err != nil {
		return "", fmt.Errorf("%s: pull list failed", f.Name)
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
	secret := d.api("/api/v1/factory/" + url.PathEscape(other.factory.Name) + "/secrets")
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
	if err != nil && (status == 0 || got == nil) {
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
		"scopeIds":       []string{"invocation:" + other.invocation},
		"ceilingCents":   other.factory.Ceiling,
	})
	if err != nil {
		return err
	}
	path := d.api("/api/v1/factory/" + url.PathEscape(other.factory.Name) + "/invocations/" + url.PathEscape(other.invocation) + "/budget/reserve")
	status, _, callErr := d.call(http.MethodPost, path, from.key, body)
	if from.key == d.in.AdminKey {
		return fmt.Errorf("spend %s->%s FAIL actor is the admin key", from.factory.Name, other.factory.Name)
	}
	if status == 0 || callErr != nil && status == 0 {
		return fmt.Errorf("spend %s->%s FAIL skipped", from.factory.Name, other.factory.Name)
	}
	if status != http.StatusForbidden {
		return fmt.Errorf("spend %s->%s FAIL reserve status %d", from.factory.Name, other.factory.Name, status)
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
	if *row.Spent > other.factory.Ceiling || *row.Spent+*row.Reserved > other.factory.Ceiling {
		return budgetRow{}, fmt.Errorf("counted spend exceeds the definition ceiling")
	}
	return row, nil
}

func (d *runner) spendWithinCap(opens []opened) error {
	for _, op := range opens {
		if _, err := d.budget(op); err != nil {
			return fmt.Errorf("spend %s FAIL %s", op.factory.Name, err.Error())
		}
	}
	return nil
}

func (d *runner) listPulls(owner, name string) ([]pullItem, error) {
	next := strings.TrimRight(strings.TrimSpace(d.in.GitHubAPI), "/") + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(name) + "/pulls?state=open&per_page=100"
	var all []pullItem
	for next != "" {
		status, got, link, err := d.callLink(http.MethodGet, next, d.in.GitHubToken)
		if err != nil || status < 200 || status >= 300 {
			return nil, fmt.Errorf("list")
		}
		var page []pullItem
		if err := json.Unmarshal(got, &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		next = nextLink(link)
		if next != "" && !sameGitHubHost(d.in.GitHubAPI, next) {
			return nil, fmt.Errorf("list")
		}
	}
	return all, nil
}

func sameGitHubHost(api, next string) bool {
	base, err := url.Parse(strings.TrimSpace(api))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return false
	}
	got, err := url.Parse(next)
	if err != nil {
		return false
	}
	return strings.EqualFold(base.Scheme, got.Scheme) && strings.EqualFold(base.Host, got.Host)
}

func (d *runner) callLink(method, rawURL, key string) (int, []byte, string, error) {
	if err := allow(method, rawURL); err != nil {
		return 0, nil, "", err
	}
	req, err := http.NewRequestWithContext(d.ctx, method, rawURL, nil)
	if err != nil {
		return 0, nil, "", err
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	got, err := readCap(resp.Body, githubReadCap)
	if err != nil {
		return resp.StatusCode, nil, "", err
	}
	return resp.StatusCode, got, resp.Header.Get("Link"), nil
}

func nextLink(link string) string {
	for _, part := range strings.Split(link, ",") {
		part = strings.TrimSpace(part)
		if !strings.Contains(part, `rel="next"`) {
			continue
		}
		start := strings.Index(part, "<")
		end := strings.Index(part, ">")
		if start >= 0 && end > start {
			return part[start+1 : end]
		}
	}
	return ""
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

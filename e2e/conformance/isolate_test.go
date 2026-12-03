package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/definition"
)

func TestExampleDefinitions(t *testing.T) {
	root := moduleRootOr(t)
	dream := filepath.Join(root, "examples", "dreaming-definition")
	widget := filepath.Join(root, "examples", "widget-factory")
	left, leftPins, err := loadFactoryPins(dream)
	if err != nil {
		t.Fatal(err)
	}
	right, rightPins, err := loadFactoryPins(widget)
	if err != nil {
		t.Fatal(err)
	}
	if left.Budget == nil || right.Budget == nil || left.Budget.CeilingCents == right.Budget.CeilingCents {
		t.Fatalf("ceilings %v %v", left.Budget, right.Budget)
	}
	if repoID(left) == repoID(right) || left.Publish.IssueKey == right.Publish.IssueKey || left.Publish.RefPrefix == right.Publish.RefPrefix {
		t.Fatal("widget definition is not isolated from the primary example")
	}
	if left.RoleSource.Seats.PathTemplate != "org/agents/{slug}/{file}" || right.RoleSource.Seats.PathTemplate != "team/roles/{slug}/{file}" {
		t.Fatalf("paths %s %s", left.RoleSource.Seats.PathTemplate, right.RoleSource.Seats.PathTemplate)
	}
	if len(leftPins.Blobs) != 17 || len(rightPins.Blobs) != 4 {
		t.Fatalf("blobs %d %d", len(leftPins.Blobs), len(rightPins.Blobs))
	}
	assertNoRoleBodies(t, dream)
	assertNoRoleBodies(t, widget)
	raw, err := json.Marshal(map[string]any{"primary": leftPins.Blobs, "second": rightPins.Blobs})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ROLE_BLOBS", string(raw))
	var buf bytes.Buffer
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	readErr := ReadDefs(dream, widget)
	_ = w.Close()
	os.Stdout = old
	_, _ = io.Copy(&buf, r)
	if readErr != nil {
		t.Fatal(readErr)
	}
	text := buf.String()
	for _, want := range []string{
		"PRIMARY_REPO=" + repoID(left),
		"SECOND_REPO=" + repoID(right),
		"PRIMARY_REF_PREFIX=" + left.Publish.RefPrefix,
		"SECOND_REF_PREFIX=" + right.Publish.RefPrefix,
		"PRIMARY_PIN=" + leftPins.Commit,
		"SECOND_PIN=" + rightPins.Commit,
	} {
		if !strings.Contains(text, want+"\n") {
			t.Fatalf("missing %s in %s", want, text)
		}
	}
	if strings.Contains(text, "ROLE.md\n") || strings.Contains(text, "AGENTS.md\n") {
		t.Fatal("read-defs printed a role body")
	}
}

func TestWidgetIsolation(t *testing.T) {
	root := moduleRootOr(t)
	dreamDir := filepath.Join(root, "examples", "dreaming-definition")
	widgetDir := filepath.Join(root, "examples", "widget-factory")
	dream, _, err := loadFactoryPins(dreamDir)
	if err != nil {
		t.Fatal(err)
	}
	widget, _, err := loadFactoryPins(widgetDir)
	if err != nil {
		t.Fatal(err)
	}
	dreamRepo := repoID(dream)
	widgetRepo := repoID(widget)
	backend := newIsoBackend(dream, widget)
	srv := httptest.NewServer(api.NewHandler(backend, "deploy-admin", nil))
	t.Cleanup(srv.Close)

	status, body := isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/runs/run_dream", "")
	isoEmpty(t, status, body, http.StatusNotFound, dream.Publish.IssueKey)
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/factory/fac_dream/tasks/task_dream", "")
	isoEmpty(t, status, body, http.StatusNotFound, "dream-task")
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/schedules/sch_dream", "")
	isoEmpty(t, status, body, http.StatusNotFound, dream.Publish.RefPrefix)
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/approvals/apr_dream:decide", `{"decision":"approve"}`)
	isoNoLeak(t, status, body, http.StatusForbidden, dream.Publish.IssueKey)
	if backend.decides != 0 {
		t.Fatal("approval decide ran")
	}
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/deliveries/del_dream:replay", `{}`)
	isoNoLeak(t, status, body, http.StatusForbidden, dream.Publish.IssueKey)
	if backend.replays != 0 {
		t.Fatal("delivery replay ran")
	}

	status, body = isoDo(t, srv, "widget-run-token", http.MethodGet, "/api/v1/factory/fac_dream/invocations/inv_dream/result", "")
	isoEmpty(t, status, body, http.StatusForbidden, dream.Publish.IssueKey)
	if backend.resultReads != 0 {
		t.Fatal("run token read the other factory")
	}

	before := backend.starts
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/agent/run", `{"factory":"fac_dream","prompt":"cross"}`)
	isoNoLeak(t, status, body, http.StatusForbidden, dream.Publish.IssueKey)
	if backend.starts != before || backend.dreamingSpent != 0 || backend.dreamingReserved != 0 {
		t.Fatalf("cross run starts=%d spent=%d reserved=%d", backend.starts, backend.dreamingSpent, backend.dreamingReserved)
	}
	before = backend.schedules
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/agent/schedules", `{"factory_id":"fac_dream","automation":"a","cron":"0 * * * *"}`)
	isoNoLeak(t, status, body, http.StatusForbidden, dream.Publish.IssueKey)
	if backend.schedules != before {
		t.Fatal("schedule insert ran")
	}
	applies := backend.applies
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/factory/fac_widget/definition:apply", "")
	isoNoLeak(t, status, body, http.StatusForbidden, "")
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/factory/fac_dream/definition:apply", "")
	isoNoLeak(t, status, body, http.StatusForbidden, "")
	status, body = isoDo(t, srv, "widget-key", http.MethodPut, "/api/v1/factory/fac_widget/definition", `{"generation":1,"files":[{"path":"factory.yaml","content":"name: widget"}]}`)
	isoNoLeak(t, status, body, http.StatusForbidden, "")
	if backend.applies != applies || backend.puts != 0 {
		t.Fatal("scoped key applied a definition")
	}
	status, body = isoDo(t, srv, "deploy-admin", http.MethodPost, "/api/v1/factory/fac_widget/definition:apply", "")
	if status != http.StatusOK {
		t.Fatalf("admin widget apply %d %s", status, body)
	}
	status, body = isoDo(t, srv, "deploy-admin", http.MethodPost, "/api/v1/factory/fac_dream/definition:apply", "")
	if status != http.StatusOK || backend.applies != applies+2 {
		t.Fatalf("admin dream apply %d applies=%d %s", status, backend.applies, body)
	}

	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/runs", "")
	if status != http.StatusOK || strings.Contains(body, "run_dream") || !strings.Contains(body, "run_widget") {
		t.Fatalf("runs %d %s", status, body)
	}
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/runs?factory_id=fac_dream", "")
	isoNoLeak(t, status, body, http.StatusForbidden, "run_dream")
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/schedules", "")
	if status != http.StatusOK || strings.Contains(body, "sch_dream") || !strings.Contains(body, "sch_widget") {
		t.Fatalf("schedules %d %s", status, body)
	}
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/schedules?factory=fac_dream", "")
	isoNoLeak(t, status, body, http.StatusForbidden, "sch_dream")
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/factory", "")
	if status != http.StatusOK || strings.Contains(body, "fac_dream") || !strings.Contains(body, "fac_widget") {
		t.Fatalf("factories %d %s", status, body)
	}
	if strings.Contains(body, "deploy-admin") {
		t.Fatal("list used the deployment admin key as the actor")
	}
	status, body = isoDo(t, srv, "widget-key", http.MethodGet, "/api/v1/agent/run-by-external-reference?provider=github&ref=dream-ref", "")
	isoEmpty(t, status, body, http.StatusNotFound, dream.Publish.IssueKey)

	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/factory/fac_dream/invocations/inv_dream/budget/reserve", `{"idempotencyKey":"k","cents":10}`)
	isoNoLeak(t, status, body, http.StatusForbidden, "")
	if backend.reserves != 0 || backend.dreamingSpent != 0 || backend.dreamingReserved != 0 {
		t.Fatalf("cross reserve reserves=%d spent=%d reserved=%d", backend.reserves, backend.dreamingSpent, backend.dreamingReserved)
	}
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/factory/fac_widget/invocations/inv_widget/budget/reserve", `{"idempotencyKey":"w","cents":15}`)
	if status != http.StatusOK {
		t.Fatalf("widget reserve %d %s", status, body)
	}
	if backend.widgetSpent != 15 || backend.widgetReserved != 15 || backend.dreamingSpent != 0 || backend.dreamingReserved != 0 {
		t.Fatalf("caps widget spent=%d reserved=%d dream spent=%d reserved=%d", backend.widgetSpent, backend.widgetReserved, backend.dreamingSpent, backend.dreamingReserved)
	}

	mints := backend.installLookups
	status, body = isoDo(t, srv, "widget-key", http.MethodPost, "/api/v1/agent/run", `{"factory":"fac_widget","prompt":"edit","repo":"`+dreamRepo+`"}`)
	if status < 400 || backend.installLookups != mints {
		t.Fatalf("foreign repo status %d lookups %d body %s", status, backend.installLookups, body)
	}
	if strings.Contains(body, "ghs_") || strings.Contains(body, dream.Publish.IssueKey) {
		t.Fatalf("assignment leaked %s", body)
	}

	secrets := map[string]map[string]string{
		"fac_dream":  {"TOKEN": "dream-value", "ONLY_DREAM": "dream-only"},
		"fac_widget": {"TOKEN": "widget-value"},
	}
	if got, ok := resolveGrant(secrets, "fac_widget", "ONLY_DREAM"); ok || got != "" {
		t.Fatalf("dream secret resolved on widget %q", got)
	}
	if got, ok := resolveGrant(secrets, "fac_widget", "TOKEN"); !ok || got != "widget-value" || strings.Contains(got, "dream-value") {
		t.Fatalf("shared name %q %v", got, ok)
	}
	if _, ok := resolveGrant(map[string]map[string]string{}, "fac_widget", "TOKEN"); ok {
		t.Fatal("unprefixed secret resolved")
	}

	published := map[string]struct{}{dreamRepo + "\x00" + dream.Publish.IssueKey: {}}
	if err := refuseIssue(dreamRepo, dream.Publish.IssueKey, published); err == nil || strings.Contains(err.Error(), "pull/9") || strings.Contains(err.Error(), dream.Publish.RefPrefix) || strings.Contains(err.Error(), widgetRepo) {
		t.Fatal(err)
	}
	if backend.installLookups != mints {
		t.Fatal("issue-key refusal minted a token")
	}

	swapped := filepath.Join(t.TempDir(), "widget")
	if err := copyDir(widgetDir, swapped); err != nil {
		t.Fatal(err)
	}
	bodyRaw, err := os.ReadFile(filepath.Join(swapped, "factory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	oldPublish := "publish:\n  enabled: true\n  repo: { codeForge: GITHUB, owner: example, name: widget }"
	newPublish := "publish:\n  enabled: true\n  repo: { codeForge: GITHUB, owner: " + dream.Publish.Repo.Owner + ", name: " + dream.Publish.Repo.Name + " }"
	if !strings.Contains(string(bodyRaw), oldPublish) {
		t.Fatal("widget publish repo marker missing")
	}
	next := strings.Replace(string(bodyRaw), oldPublish, newPublish, 1)
	if err := os.WriteFile(filepath.Join(swapped, "factory.yaml"), []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	_, diags := definition.LoadDir(swapped)
	if !hasDiag(diags, "publish.repo is not in repositories") {
		t.Fatalf("publish repo accepted: %+v", diags)
	}
	if backend.installLookups != mints {
		t.Fatal("publish repo check minted a token")
	}

	attestWidget(t)
}

func attestWidget(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	roster := []byte("agents:\n  - slug: lead\n    role: lead\n")
	role := []byte("widget-role\n")
	must(t, os.MkdirAll(filepath.Join(dir, "team", "roles", "lead"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "team", "roster.yaml"), roster, 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "team", "roles", "lead", "ROLE.md"), role, 0o644))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=widget", "GIT_AUTHOR_EMAIL=widget@example.com", "GIT_COMMITTER_NAME=widget", "GIT_COMMITTER_EMAIL=widget@example.com"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	git("init", "-b", "main")
	git("add", "team")
	git("commit", "-m", "roles")
	commit := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "HEAD"))
	persona := definition.NativePersona{Name: "lead", Files: []definition.RoleFile{{Name: "ROLE.md", Bytes: role}}}
	tree := definition.NativeTree{Personas: []definition.NativePersona{persona}}
	wrong := definition.RoleLayout{RosterPath: "team/roster.yaml", PathTemplate: "org/agents/{slug}/{file}", Files: []string{"ROLE.md"}}
	err := definition.AttestRoleSource(context.Background(), dir, commit, tree, wrong)
	if err == nil || !strings.Contains(err.Error(), "absent object") || !strings.Contains(err.Error(), "org/agents/") {
		t.Fatal(err)
	}
	right := wrong
	right.PathTemplate = "team/roles/{slug}/{file}"
	if err := definition.AttestRoleSource(context.Background(), dir, commit, tree, right); err != nil {
		t.Fatal(err)
	}
}

func refuseIssue(targetRepo, issueKey string, published map[string]struct{}) error {
	if _, taken := published[targetRepo+"\x00"+issueKey]; taken {
		return errIssueTaken
	}
	return nil
}

var errIssueTaken = errString("issue key is already published")

type errString string

func (e errString) Error() string { return string(e) }

func resolveGrant(grants map[string]map[string]string, factoryID, name string) (string, bool) {
	row, ok := grants[factoryID]
	if !ok {
		return "", false
	}
	value, ok := row[name]
	return value, ok && value != ""
}

type isoBackend struct {
	dream, widget                    definition.Factory
	starts, schedules, applies, puts int
	decides, replays, reserves       int
	installLookups, resultReads      int
	dreamingSpent, dreamingReserved  int64
	widgetSpent, widgetReserved      int64
}

func newIsoBackend(dream, widget definition.Factory) *isoBackend {
	return &isoBackend{dream: dream, widget: widget}
}

func (b *isoBackend) FactoryIDForKey(_ context.Context, token string) (string, bool, error) {
	if token == "widget-key" {
		return "fac_widget", true, nil
	}
	return "", false, nil
}

func (b *isoBackend) ResolveFactoryID(_ context.Context, nameOrID string) (string, error) {
	switch nameOrID {
	case "fac_dream", b.dream.Name, repoID(b.dream):
		return "fac_dream", nil
	case "fac_widget", b.widget.Name, repoID(b.widget):
		return "fac_widget", nil
	default:
		return "", api.ErrNotFound
	}
}

func (b *isoBackend) ListFactories(context.Context) ([]api.Factory, error) {
	return []api.Factory{{ID: "fac_dream", Name: b.dream.Name}, {ID: "fac_widget", Name: b.widget.Name}}, nil
}

func (b *isoBackend) GetFactory(_ context.Context, id string) (api.Factory, error) {
	for _, factory := range []api.Factory{{ID: "fac_dream", Name: b.dream.Name}, {ID: "fac_widget", Name: b.widget.Name}} {
		if factory.ID == id || factory.Name == id {
			return factory, nil
		}
	}
	return api.Factory{}, api.ErrNotFound
}

func (b *isoBackend) ValidateDefinition(context.Context, string, io.Reader) ([]api.Diagnostic, error) {
	return nil, nil
}

func (b *isoBackend) ApplyDefinition(_ context.Context, _ string) (api.DefinitionRef, []api.Diagnostic, error) {
	b.applies++
	return api.DefinitionRef{}, nil, nil
}

func (b *isoBackend) PublishDefinition(context.Context, string, api.DefinitionPushRequest) (api.DefinitionPushResponse, error) {
	b.puts++
	return api.DefinitionPushResponse{}, nil
}

func (b *isoBackend) ListAgents(context.Context, string) ([]api.Agent, error) { return nil, nil }

func (b *isoBackend) StartRun(_ context.Context, req api.RunRequest) (api.Run, error) {
	factory, err := b.ResolveFactoryID(context.Background(), req.Factory)
	if err != nil {
		return api.Run{}, err
	}
	allowed := repoID(b.widget)
	if factory == "fac_dream" {
		allowed = repoID(b.dream)
	}
	if req.Repo != "" && req.Repo != allowed {
		return api.Run{}, api.ErrNotFound
	}
	b.starts++
	return api.Run{ID: "run_new", Status: "queued", FactoryID: factory}, nil
}

func (b *isoBackend) GetRun(_ context.Context, id string) (api.Run, error) {
	switch id {
	case "run_dream":
		return api.Run{ID: id, Status: "running", FactoryID: "fac_dream", Title: b.dream.Publish.IssueKey}, nil
	case "run_widget":
		return api.Run{ID: id, Status: "running", FactoryID: "fac_widget", Title: "widget"}, nil
	default:
		return api.Run{}, api.ErrNotFound
	}
}

func (b *isoBackend) ListRuns(_ context.Context, filter api.RunFilter) ([]api.Run, error) {
	rows := []api.Run{
		{ID: "run_dream", Status: "running", FactoryID: "fac_dream", Title: b.dream.Publish.IssueKey},
		{ID: "run_widget", Status: "running", FactoryID: "fac_widget", Title: "widget"},
	}
	var out []api.Run
	for _, row := range rows {
		if filter.FactoryID == "" || row.FactoryID == filter.FactoryID {
			out = append(out, row)
		}
	}
	if out == nil {
		out = []api.Run{}
	}
	return out, nil
}

func (b *isoBackend) CancelRun(context.Context, string) (api.Run, error) {
	return api.Run{}, api.ErrNotFound
}

func (b *isoBackend) IngestEvents(context.Context, string, string, int, [][]byte) error {
	return api.ErrUnauthorized
}

func (b *isoBackend) GetTask(_ context.Context, _, id string) (api.Task, error) {
	if id == "task_dream" {
		return api.Task{ID: id, FactoryID: "fac_dream", Title: "dream-task", Stage: "triage", Status: "open"}, nil
	}
	return api.Task{}, api.ErrNotFound
}

func (b *isoBackend) WorkItemFactory(_ context.Context, id string) (string, error) {
	if id == "task_dream" {
		return "fac_dream", nil
	}
	return "", api.ErrNotFound
}

func (b *isoBackend) CreateTask(context.Context, string, api.TaskRequest) (api.Task, error) {
	return api.Task{}, api.ErrNotFound
}
func (b *isoBackend) ListTasks(context.Context, string, api.TaskFilter) ([]api.Task, error) {
	return nil, nil
}
func (b *isoBackend) CancelTask(context.Context, string, string) (api.Task, error) {
	return api.Task{}, api.ErrNotFound
}
func (b *isoBackend) ListApprovals(context.Context, string, bool) ([]api.Approval, error) {
	return nil, nil
}
func (b *isoBackend) DecideApproval(context.Context, string, string, string, string) (api.Approval, error) {
	b.decides++
	return api.Approval{}, nil
}
func (b *isoBackend) ApprovalFactory(_ context.Context, id string) (string, error) {
	if id == "apr_dream" {
		return "fac_dream", nil
	}
	return "", api.ErrNotFound
}
func (b *isoBackend) ListDeliveries(context.Context, string, string, int) ([]api.Delivery, error) {
	return nil, nil
}
func (b *isoBackend) ReplayDelivery(context.Context, string) (api.Delivery, error) {
	b.replays++
	return api.Delivery{}, nil
}
func (b *isoBackend) DeliveryFactory(_ context.Context, id string) (string, error) {
	if id == "del_dream" {
		return "fac_dream", nil
	}
	return "", api.ErrNotFound
}
func (b *isoBackend) ListSchedules(_ context.Context, factoryID string) ([]api.Schedule, error) {
	rows := []api.Schedule{
		{ID: "sch_dream", FactoryID: "fac_dream", Automation: "dream", Cron: "0 * * * *"},
		{ID: "sch_widget", FactoryID: "fac_widget", Automation: "widget", Cron: "0 * * * *"},
	}
	var out []api.Schedule
	for _, row := range rows {
		if factoryID == "" || row.FactoryID == factoryID {
			out = append(out, row)
		}
	}
	return out, nil
}
func (b *isoBackend) GetSchedule(_ context.Context, id string) (api.Schedule, error) {
	switch id {
	case "sch_dream":
		return api.Schedule{ID: id, FactoryID: "fac_dream", Automation: "dream", Cron: "0 * * * *"}, nil
	case "sch_widget":
		return api.Schedule{ID: id, FactoryID: "fac_widget", Automation: "widget", Cron: "0 * * * *"}, nil
	default:
		return api.Schedule{}, api.ErrNotFound
	}
}
func (b *isoBackend) CreateSchedule(context.Context, api.ScheduleRequest) (api.Schedule, error) {
	b.schedules++
	return api.Schedule{}, nil
}
func (b *isoBackend) UpdateSchedule(context.Context, string, api.SchedulePatch) (api.Schedule, error) {
	return api.Schedule{}, api.ErrNotFound
}
func (b *isoBackend) DeleteSchedule(context.Context, string) error { return api.ErrNotFound }
func (b *isoBackend) SetSchedulePaused(context.Context, string, bool) (api.Schedule, error) {
	return api.Schedule{}, api.ErrNotFound
}
func (b *isoBackend) RunByExternalReference(context.Context, string, string) (api.ExternalRun, error) {
	return api.ExternalRun{Provider: "github", ExternalRef: "dream-ref", Run: &api.Run{ID: "run_dream", FactoryID: "fac_dream", Title: b.dream.Publish.IssueKey}}, nil
}

func (b *isoBackend) ReserveNative(_ context.Context, factoryUID, _ string, req api.NativeReserveRequest) (api.NativeReservation, error) {
	b.reserves++
	if factoryUID == "fac_widget" {
		b.widgetReserved += req.Cents
		b.widgetSpent += req.Cents
		return api.NativeReservation{ID: "hold_widget"}, nil
	}
	b.dreamingReserved += req.Cents
	b.dreamingSpent += req.Cents
	return api.NativeReservation{ID: "hold_dream"}, nil
}

func (b *isoBackend) OpenNativeTree(context.Context, string, string, api.NativeTreeRequest) (api.NativeTreeOpened, error) {
	return api.NativeTreeOpened{}, api.ErrNotFound
}
func (b *isoBackend) DelegateNative(context.Context, string, string, api.NativeDelegateRequest) (api.NativeDelegateResult, error) {
	return api.NativeDelegateResult{}, api.ErrNotFound
}
func (b *isoBackend) ActivateNative(context.Context, string, string, api.NativeActivateRequest) (api.NativeActivation, error) {
	return api.NativeActivation{}, api.ErrNotFound
}
func (b *isoBackend) ParkNative(context.Context, string, string, api.NativeParkRequest) (api.NativeActivation, error) {
	return api.NativeActivation{}, api.ErrNotFound
}
func (b *isoBackend) WakeNativeRun(context.Context, string, string, api.NativeWakeRunRequest) (api.NativeWakeRunResult, error) {
	return api.NativeWakeRunResult{}, api.ErrNotFound
}
func (b *isoBackend) JoinNative(context.Context, string, string) (api.NativeJoinResult, error) {
	return api.NativeJoinResult{}, api.ErrNotFound
}
func (b *isoBackend) CancelNativeSubtree(context.Context, string, string, bool) (api.NativeSubtreeResult, error) {
	return api.NativeSubtreeResult{}, api.ErrNotFound
}
func (b *isoBackend) BoardResumeNative(context.Context, string, string, api.NativeActivateRequest) (api.NativeBoardResume, error) {
	return api.NativeBoardResume{}, api.ErrNotFound
}
func (b *isoBackend) CompleteNative(context.Context, string, string, bool) (api.NativeActivation, error) {
	return api.NativeActivation{}, api.ErrNotFound
}
func (b *isoBackend) SettleNative(context.Context, string, string, api.NativeSettleRequest) (api.NativeSettlement, error) {
	return api.NativeSettlement{}, api.ErrNotFound
}
func (b *isoBackend) AdmitNative(context.Context, string, string, api.NativeAdmitRequest) (api.NativeAdmitResult, error) {
	return api.NativeAdmitResult{}, api.ErrNotFound
}
func (b *isoBackend) AuthorizeNativeCeiling(context.Context, string, api.NativeCeilingRequest) (api.NativeCeilingAudit, error) {
	return api.NativeCeilingAudit{}, api.ErrNotFound
}
func (b *isoBackend) ListNativeTrees(context.Context, string) ([]api.NativeTreeView, error) {
	return nil, nil
}
func (b *isoBackend) GetInvocationResult(context.Context, string, string, api.InvocationPrincipal) (api.InvocationResult, error) {
	b.resultReads++
	return api.InvocationResult{}, nil
}

func isoDo(t *testing.T, srv *httptest.Server, key, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, string(raw)
}

func isoEmpty(t *testing.T, status int, body string, want int, absent string) {
	t.Helper()
	if status != want || len(bytes.TrimSpace([]byte(body))) != 0 || (absent != "" && strings.Contains(body, absent)) {
		t.Fatalf("status %d body %q", status, body)
	}
}

func isoNoLeak(t *testing.T, status int, body string, want int, absent string) {
	t.Helper()
	if status != want || (absent != "" && strings.Contains(body, absent)) {
		t.Fatalf("status %d body %q", status, body)
	}
}

func assertNoRoleBodies(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		switch entry.Name() {
		case "AGENTS.md", "HEARTBEAT.md", "SOUL.md", "TOOLS.md", "ROLE.md", "roster.yaml":
			return errString(path + " is a role file body")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(body, []byte("synthetic-seat-marker")) || bytes.Contains(body, []byte("# Role")) {
			return errString(path + " contains a role body")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func hasDiag(diags []definition.Diagnostic, text string) bool {
	for _, diag := range diags {
		if diag.Severity == definition.SeverityError && strings.Contains(diag.Message, text) {
			return true
		}
	}
	return false
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o644)
	})
}

func moduleRootOr(t *testing.T) string {
	t.Helper()
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func gitOutput(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

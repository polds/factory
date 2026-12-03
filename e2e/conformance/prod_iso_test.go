package conformance

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/artifacts"
	"github.com/polds/factory/internal/invocation"
	"github.com/polds/factory/internal/protocol"
	"github.com/polds/factory/internal/server"
	"github.com/polds/factory/internal/store"
)

func TestLiveRegistersBoth(t *testing.T) {
	root := moduleRootOr(t)
	primary := filepath.Join(t.TempDir(), "primary")
	second := filepath.Join(t.TempDir(), "second")
	if err := copyDir(filepath.Join(root, "examples", "dreaming-definition"), primary); err != nil {
		t.Fatal(err)
	}
	if err := copyDir(filepath.Join(root, "examples", "widget-factory"), second); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	ctx := context.Background()
	pair := openPair(t, ctx, primary, second, nil)
	names := map[string]bool{}
	for _, factory := range pair.factories {
		names[factory.Name] = true
		if factory.Name == "widget" {
			pair.srv.PutRoleCache(factory.ID, "bc602bf467836362e8f6ee9784e2540904ab99c1", second)
		}
	}
	if !names["dreaming"] || !names["widget"] {
		t.Fatalf("factories %+v", pair.factories)
	}
}

func TestProductionIsolation(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	ctx := context.Background()
	primary := writeIsoFactory(t, "dreaming", "northstar-ai-labs", "dreaming", "dreaming#454", "factory/dreaming-454-", 2500, "tokenagent", "WIDGET_TOKEN")
	second := writeIsoFactory(t, "widget", "example", "widget", "widget#1", "factory/draft-", 900, "tokenagent", "WIDGET_TOKEN")
	mustFile(t, filepath.Join(second, "agents", "dreamagent", "agent.md"), agentMD("DREAM_TOKEN"))
	mustFile(t, filepath.Join(second, "agents", "mintagent", "agent.md"), agentMD("GH_TOKEN"))
	mustFile(t, filepath.Join(second, "agents", "plainagent", "agent.md"), agentMD("UNPREFIXED"))
	var installs int
	var mu sync.Mutex
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/installation") {
			mu.Lock()
			installs++
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":1,"token":"ghs_not_used"}`))
	}))
	t.Cleanup(gh.Close)
	secrets := map[string]map[string]string{}
	pair := openPair(t, ctx, primary, second, &pairOpts{git: gh.URL, secrets: secrets, processSecrets: map[string]string{"UNPREFIXED": "shared-value"}})
	var dreamID, widgetID string
	for _, factory := range pair.factories {
		switch factory.Name {
		case "dreaming":
			dreamID = factory.ID
		case "widget":
			widgetID = factory.ID
		}
	}
	if dreamID == "" || widgetID == "" {
		t.Fatalf("factories %+v", pair.factories)
	}
	secrets[widgetID] = map[string]string{"WIDGET_TOKEN": "widget-value", "GH_TOKEN": "widget-gh"}
	secrets[dreamID] = map[string]string{"WIDGET_TOKEN": "dream-value", "DREAM_TOKEN": "dream-only", "GH_TOKEN": "dream-gh"}

	agents, err := pair.st.ListAgents(ctx, widgetID)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]string{}
	for _, agent := range agents {
		byName[agent.Name] = agent.ID
	}
	for _, name := range []string{"tokenagent", "dreamagent", "mintagent", "plainagent"} {
		if byName[name] == "" {
			t.Fatalf("missing agent %s in %+v", name, agents)
		}
	}
	worker := dialIso(t, pair.base, pair.workerKey)
	defer worker.close()

	tokenRun, err := pair.st.CreateRun(ctx, store.NewRun{
		FactoryID: widgetID, AgentID: byName["tokenagent"], Pool: "standard",
		Priority: store.PriorityInteractive, Prompt: "token", Repo: "example/widget",
	})
	if err != nil {
		t.Fatal(err)
	}
	asg, ok := worker.readAssignment(8 * time.Second)
	if !ok {
		t.Fatal("widget token assignment was not delivered")
	}
	if asg.EnvVars["WIDGET_TOKEN"] != "widget-value" || strings.Contains(asg.EnvVars["WIDGET_TOKEN"], "dream-value") {
		t.Fatalf("WIDGET_TOKEN %q", asg.EnvVars["WIDGET_TOKEN"])
	}
	if strings.Contains(strings.Join(envValues(asg.EnvVars), "\n"), "dream-only") || strings.Contains(strings.Join(envValues(asg.EnvVars), "\n"), "dream-value") {
		t.Fatal("assignment contains another factory's secret")
	}
	runToken := asg.EnvVars["FACTORY_RUN_TOKEN"]
	if runToken == "" {
		t.Fatal("assignment has no FACTORY_RUN_TOKEN")
	}

	dreamRun, err := pair.st.CreateRun(ctx, store.NewRun{
		FactoryID: dreamID, AgentID: byName["tokenagent"], Pool: "standard",
		Priority: store.PriorityInteractive, Prompt: "other", Repo: "northstar-ai-labs/dreaming", Title: "dreaming#454",
	})
	if err != nil {
		t.Fatal(err)
	}
	// docs/16:333 asks for 403 or 404. Ingest returns 401 for a run token that
	// does not match the run. #251 tracks the status. The body is uniform.
	status, body := isoHTTP(t, pair.base, runToken, http.MethodPost, "/api/v1/agent/runs/"+dreamRun.ID+"/events:ingest", "{}\n", map[string]string{"X-Factory-Event-Index": "0"})
	if status != http.StatusUnauthorized {
		t.Fatalf("run token on the other factory: %d %s", status, body)
	}
	missingStatus, missingBody := isoHTTP(t, pair.base, runToken, http.MethodPost, "/api/v1/agent/runs/run_missing/events:ingest", "{}\n", map[string]string{"X-Factory-Event-Index": "0"})
	garbageStatus, garbageBody := isoHTTP(t, pair.base, "not-a-run-token", http.MethodPost, "/api/v1/agent/runs/"+dreamRun.ID+"/events:ingest", "{}\n", map[string]string{"X-Factory-Event-Index": "0"})
	if missingStatus != http.StatusUnauthorized || garbageStatus != http.StatusUnauthorized || missingBody != body || garbageBody != body {
		t.Fatalf("ingest oracle status %d/%d bodies %q %q %q", missingStatus, garbageStatus, body, missingBody, garbageBody)
	}
	for _, leaked := range []string{"dreaming#454", "factory/dreaming-454-", "dream-only", "dream-value"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("body contains %s: %s", leaked, body)
		}
	}
	_ = tokenRun

	if _, err := pair.st.CreateRun(ctx, store.NewRun{
		FactoryID: widgetID, AgentID: byName["dreamagent"], Pool: "standard",
		Priority: store.PriorityInteractive, Prompt: "cross-secret", Repo: "example/widget",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := pair.st.CreateRun(ctx, store.NewRun{
		FactoryID: widgetID, AgentID: byName["plainagent"], Pool: "standard",
		Priority: store.PriorityInteractive, Prompt: "unprefixed", Repo: "example/widget",
	}); err != nil {
		t.Fatal(err)
	}
	waitFailed(t, pair.st, widgetID, "cross-secret")
	waitFailed(t, pair.st, widgetID, "unprefixed")
	if extra, ok := worker.readAssignment(500 * time.Millisecond); ok {
		blob := strings.Join(envValues(extra.EnvVars), "\n")
		if strings.Contains(blob, "dream-only") || strings.Contains(blob, "shared-value") {
			t.Fatalf("failed secret was injected: %s", blob)
		}
	}

	mu.Lock()
	before := installs
	mu.Unlock()
	if _, err := pair.st.CreateRun(ctx, store.NewRun{
		FactoryID: widgetID, AgentID: byName["mintagent"], Pool: "standard",
		Priority: store.PriorityInteractive, Prompt: "foreign", Repo: "northstar-ai-labs/dreaming",
	}); err != nil {
		t.Fatal(err)
	}
	waitFailed(t, pair.st, widgetID, "foreign")
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	after := installs
	mu.Unlock()
	if after != before {
		t.Fatalf("foreign repo mint lookups %d", after-before)
	}

	item, err := pair.st.CreateWorkItem(ctx, store.NewWorkItem{
		FactoryID: widgetID, Source: store.SourceManual, Title: "budget", Stage: store.StagePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := pair.st.InsertInvocation(ctx, store.InsertInvocationParams{
		FactoryID: widgetID, ProfileName: "scan", SourceOccurrenceKey: "iso-budget",
		CanonicalDigest: "digest-iso", DefinitionDigest: "def", State: invocation.StateAccepted,
		Intent: "new", Priority: "interactive", WorkItemID: item.ID,
		TargetRepository: "example/widget",
		PrincipalJSON:    json.RawMessage(`{"kind":"api-key","actor":"api-key"}`),
	})
	if err != nil || !inv.Created {
		t.Fatal(err)
	}
	reserveBody := fmt.Sprintf(`{"idempotencyKey":"iso-hold","cents":15,"ceilingCents":900,"scopeIds":[%q]}`, "invocation:"+inv.Row.ID)
	status, body = isoHTTP(t, pair.base, pair.apiKey, http.MethodPost, "/api/v1/factory/"+widgetID+"/invocations/"+inv.Row.ID+"/budget/reserve", reserveBody, nil)
	if status != http.StatusOK {
		t.Fatalf("reserve %d %s", status, body)
	}
	widgetBudget, err := pair.st.FactoryBudget(ctx, widgetID, "")
	if err != nil {
		t.Fatal(err)
	}
	dreamBudget, err := pair.st.FactoryBudget(ctx, dreamID, "")
	if err != nil {
		t.Fatal(err)
	}
	if widgetBudget.ReservedCents < 15 {
		t.Fatalf("widget budget %+v", widgetBudget)
	}
	if dreamBudget.ReservedCents != 0 || dreamBudget.SpentCents != 0 {
		t.Fatalf("dream budget %+v", dreamBudget)
	}
}

type pairOpts struct {
	git            string
	secrets        map[string]map[string]string
	processSecrets map[string]string
}

type openedPair struct {
	srv       *server.Server
	st        *store.Store
	base      string
	apiKey    string
	workerKey string
	factories []api.Factory
}

func openPair(t *testing.T, ctx context.Context, primary, second string, opts *pairOpts) openedPair {
	t.Helper()
	if opts == nil {
		opts = &pairOpts{}
	}
	dsn := privateDatabase(t, ctx)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	stage, err := stageDefinition(primary)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stage) })
	if opts.secrets == nil {
		opts.secrets = map[string]map[string]string{}
	}
	cfg := server.Config{
		DatabaseURL: baseDSN(t, dsn), APIKey: "iso-admin", WorkerAPIKey: "iso-worker",
		DefinitionPath: stage, TaskServerURL: "http://127.0.0.1:1",
		InferenceBaseURL: "http://127.0.0.1:9", InferenceAPIKey: "sk-iso",
		SpendPrice: string(mustPrice(t)), WorkerPool: "standard", WorkerPlatform: "linux",
		WorkerMaxConcurrent: 4, Console: "off",
		GitHubAppID: 4242, GitHubAppKey: key, GitHubTokenMode: "app", GitHubAPIBase: opts.git,
		DefinitionSource: "api",
		FactorySecrets:   opts.secrets,
		Secrets:          opts.processSecrets,
		S3: artifacts.S3{
			Endpoint: os.Getenv("FACTORY_TEST_S3_ENDPOINT"), Bucket: "factory",
			AccessKey: envOr(t, "FACTORY_TEST_S3_KEY", "factoryadmin"),
			SecretKey: envOr(t, "FACTORY_TEST_S3_SECRET", "factorysecret"),
			Region:    "us-east-1", PathStyle: true,
		},
	}
	if strings.TrimSpace(cfg.S3.Endpoint) == "" {
		cfg.S3 = artifacts.S3{}
	}
	srv, err := server.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	loaded, _, err := loadFactoryPins(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := putDefinitionDir(ctx, ts.URL, "iso-admin", loaded.Name, second); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	factories, err := srv.ListFactories(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return openedPair{srv: srv, st: st, base: ts.URL, apiKey: "iso-admin", workerKey: "iso-worker", factories: factories}
}

func writeIsoFactory(t *testing.T, name, owner, repo, issue, prefix string, ceiling int, agent, secret string) string {
	t.Helper()
	dir := t.TempDir()
	mustFile(t, filepath.Join(dir, "factory.yaml"), `
schemaVersion: v1alpha1
name: `+name+`
repositories:
  - { codeForge: GITHUB, owner: `+owner+`, name: `+repo+` }
roleSource:
  repo: { codeForge: GITHUB, owner: `+owner+`, name: `+repo+` }
  roster: { path: org/roster.yaml }
  seats:
    pathTemplate: "org/agents/{slug}/{file}"
    files: [ROLE.md]
native:
  limits: { maxDepth: 2, absoluteMaxDepth: 8 }
  root: lead
  implementer: worker
  reviewer: reviewer
  seats: [lead, worker, reviewer]
budget:
  ceilingCents: `+itoa(ceiling)+`
evidence:
  package: oracle
  mutation: oracle/tenant_test.go
publish:
  enabled: true
  repo: { codeForge: GITHUB, owner: `+owner+`, name: `+repo+` }
  issueKey: `+issue+`
  refPrefix: `+prefix+`
agentDefaults:
  model: auto
  runner: local
  pool: standard
`)
	mustFile(t, filepath.Join(dir, "agents", agent, "agent.md"), agentMD(secret))
	mustFile(t, filepath.Join(dir, "runners", "local.yaml"), "description: Local runner\nplatform:\n  os: linux\n  arch: x86_64\n")
	pins := `{"commit":"` + strings.Repeat("ab", 20) + `","blobs":{"org/roster.yaml":"` + strings.Repeat("cd", 20) + `"}}`
	mustFile(t, filepath.Join(dir, "role-pins.json"), pins+"\n")
	return dir
}

func agentMD(secret string) string {
	return "---\ndescription: iso\nagentType: IMPLEMENT\nmodel: bound-model\npool: standard\nsecrets: [" + secret + "]\n---\n\nDo the stage.\n"
}

func privateDatabase(t *testing.T, ctx context.Context) string {
	t.Helper()
	base := os.Getenv("FACTORY_TEST_DATABASE_URL")
	var entropy [8]byte
	if _, err := rand.Read(entropy[:]); err != nil {
		t.Fatal(err)
	}
	name := "iso_" + hex.EncodeToString(entropy[:])
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		_ = admin.Close(ctx)
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
		_ = admin.Close(context.Background())
	})
	parsed, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	parsed.Path = "/" + name
	query := parsed.Query()
	query.Del("search_path")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func mustPrice(t *testing.T) []byte {
	t.Helper()
	raw, err := json.Marshal(workedPrice())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func itoa(n int) string {
	return strconvItoa(n)
}

func strconvItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func envValues(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for _, value := range env {
		out = append(out, value)
	}
	return out
}

func waitFailed(t *testing.T, st *store.Store, factoryID, prompt string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := st.ListRuns(context.Background(), store.RunFilter{FactoryID: factoryID, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Prompt == prompt && (row.Status == store.StatusFailed || row.Status == store.StatusSucceeded) {
				if row.Status != store.StatusFailed {
					t.Fatalf("%s status %s", prompt, row.Status)
				}
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s did not fail", prompt)
}

type isoWorker struct {
	conn *websocket.Conn
}

func dialIso(t *testing.T, base, workerKey string) *isoWorker {
	t.Helper()
	rawURL := "ws" + strings.TrimPrefix(base, "http") + "/api/v1/selfhosted/worker/ws?worker_id=iso-worker"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer "+workerKey)
	conn, resp, err := websocket.DefaultDialer.Dial(rawURL, hdr)
	if err != nil {
		if resp != nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			t.Fatalf("dial %v %s", err, body)
		}
		t.Fatal(err)
	}
	return &isoWorker{conn: conn}
}

func (w *isoWorker) close() {
	if w != nil && w.conn != nil {
		_ = w.conn.Close()
	}
}

func (w *isoWorker) readAssignment(d time.Duration) (protocol.TaskAssignment, bool) {
	_ = w.conn.SetReadDeadline(time.Now().Add(d))
	_, raw, err := w.conn.ReadMessage()
	if err != nil {
		return protocol.TaskAssignment{}, false
	}
	var env protocol.Envelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Type != protocol.TypeTaskAssignment {
		return protocol.TaskAssignment{}, false
	}
	var asg protocol.TaskAssignment
	if err := json.Unmarshal(env.Data, &asg); err != nil {
		return protocol.TaskAssignment{}, false
	}
	return asg, true
}

func isoHTTP(t *testing.T, base, key, method, path, body string, headers map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return res.StatusCode, string(raw)
}

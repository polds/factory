package tf

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

func TestMissingInputsDoNotInstallOrSubstitute(t *testing.T) {
	called := false
	code, text := Live(context.Background(), Inputs{}, func(context.Context, []string) ([]byte, error) {
		called = true
		return nil, nil
	})
	if code == 0 || called {
		t.Fatalf("code %d called %v", code, called)
	}
	for _, want := range []string{"cluster FAIL missing", "chart FAIL missing", "image tag FAIL empty or latest", "definition A FAIL missing", "definition B FAIL missing"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if strings.Contains(text, "widget-factory") || strings.Contains(text, "ghcr.io/acme") {
		t.Fatalf("substituted a fixture: %s", text)
	}
	if strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
}

func TestLatestAndAcmeDoNotInstall(t *testing.T) {
	chart := t.TempDir()
	in := readyInputs(t, chart, "defs/alpha", "defs/beta")
	in.ImageTag = "latest"
	called := false
	run := func(context.Context, []string) ([]byte, error) {
		called = true
		return nil, nil
	}
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "image tag FAIL empty or latest") {
		t.Fatalf("%v", err)
	}
	if err := Execute(context.Background(), in, run); err == nil || called {
		t.Fatalf("err %v called %v", err, called)
	}
	in.ImageTag = "1a2b3c4d"
	in.Chart = "ghcr.io/acme/factory"
	called = false
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "chart FAIL ghcr.io/acme") {
		t.Fatalf("%v", err)
	}
	if err := Execute(context.Background(), in, run); err == nil || called {
		t.Fatalf("acme install err %v called %v", err, called)
	}
}

func TestHelmUsesThePinnedTag(t *testing.T) {
	chart := t.TempDir()
	in := readyInputs(t, chart, "defs/alpha", "defs/beta")
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	if plan.A.Ceiling != 2500 || plan.B.Ceiling != 2500 || plan.A.Repo == plan.B.Repo {
		t.Fatalf("defs %+v %+v", plan.A, plan.B)
	}
	if plan.A.Repo != "alpha/one" || plan.B.Repo != "beta/two" {
		t.Fatalf("repos %s %s", plan.A.Repo, plan.B.Repo)
	}
	var sawTemplate, sawInstall bool
	err = Execute(context.Background(), in, func(_ context.Context, argv []string) ([]byte, error) {
		joined := strings.Join(argv, " ")
		if strings.Contains(joined, "ghcr.io/acme") || strings.Contains(joined, "latest") || strings.Contains(joined, "widget-factory") {
			t.Fatalf("argv %s", joined)
		}
		if !strings.Contains(joined, "global.image.tag=1a2b3c4d") {
			t.Fatalf("tag missing in %s", joined)
		}
		switch argv[1] {
		case "template":
			sawTemplate = true
			return []byte("image: ghcr.io/polds/factoryd:1a2b3c4d\n"), nil
		case "upgrade":
			sawInstall = true
			if !strings.Contains(joined, "--kube-context tf-cluster") {
				t.Fatalf("context %s", joined)
			}
			return nil, nil
		default:
			t.Fatalf("argv %s", joined)
		}
		return nil, nil
	})
	if err != nil || !sawTemplate || !sawInstall {
		t.Fatalf("err %v template %v install %v", err, sawTemplate, sawInstall)
	}
}

func TestRenderedAcmeDoesNotInstall(t *testing.T) {
	chart := t.TempDir()
	in := readyInputs(t, chart, "defs/alpha", "defs/beta")
	err := Execute(context.Background(), in, func(_ context.Context, argv []string) ([]byte, error) {
		if argv[1] == "upgrade" {
			t.Fatal("install ran")
		}
		return []byte("ghcr.io/acme/factoryd:1a2b3c4d"), nil
	})
	if err == nil || !strings.Contains(err.Error(), "ghcr.io/acme") {
		t.Fatal(err)
	}
}

func TestSameRepoAndRoleBodyFailClosed(t *testing.T) {
	same := t.TempDir()
	beta := filepath.Join(same, "beta")
	if err := copyDef("defs/alpha", beta); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(beta, "factory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	body = bytes.ReplaceAll(body, []byte("name: alpha"), []byte("name: beta"))
	if err := os.WriteFile(filepath.Join(beta, "factory.yaml"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	chart := t.TempDir()
	in := readyInputs(t, chart, "defs/alpha", beta)
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "repos FAIL same repository") {
		t.Fatalf("%v", err)
	}

	role := t.TempDir()
	if err := copyDef("defs/alpha", role); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(role, "ROLE.md"), []byte("seat text"), 0o644); err != nil {
		t.Fatal(err)
	}
	in.DefA = role
	in.DefB = "defs/beta"
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "definition A FAIL role body") {
		t.Fatalf("%v", err)
	}
}

func TestAdminKeyIsNotTheActor(t *testing.T) {
	chart := t.TempDir()
	in := readyInputs(t, chart, "defs/alpha", "defs/beta")
	in.KeyA = in.AdminKey
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	t.Cleanup(srv.Close)
	in.API = srv.URL
	in.GitHubAPI = srv.URL
	code, text := Drive(context.Background(), in, srv.Client())
	if code == 0 || called || !strings.Contains(text, "key A FAIL actor is the admin key") || strings.Contains(text, "tf live PASS") {
		t.Fatalf("code %d called %v\n%s", code, called, text)
	}
}

func TestTemplatesAreBlobIDs(t *testing.T) {
	blob := regexp.MustCompile(`^[0-9a-f]{40}$`)
	for _, dir := range []string{"defs/alpha", "defs/beta"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			if _, banned := roleBodyNames[d.Name()]; banned {
				t.Fatalf("role body %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "role-pins.json"))
		if err != nil {
			t.Fatal(err)
		}
		var pins struct {
			Blobs  map[string]string `json:"blobs"`
			Commit string            `json:"commit"`
		}
		if err := json.Unmarshal(raw, &pins); err != nil {
			t.Fatal(err)
		}
		if !blob.MatchString(pins.Commit) || len(pins.Blobs) == 0 {
			t.Fatalf("pins %+v", pins)
		}
		for path, id := range pins.Blobs {
			if !blob.MatchString(id) || strings.Contains(path, "..") {
				t.Fatalf("blob %s %s", path, id)
			}
		}
	}
}

func TestNoDriverCeilingConstant(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.Contains(body, []byte("2500")) || bytes.Contains(body, []byte("widget-factory")) {
			t.Errorf("%s embeds a ceiling or the widget fixture", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOpenRejectsMissingHierarchyAndRoster(t *testing.T) {
	// The fixture is the check: a body the real server rejects must not open.
	w := &world{mode: "ok", ceilings: map[string][]int64{}, caps: map[string]int64{}, reserved: map[string]int64{}}
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	for _, body := range []string{
		`{"ceilingCents":2500,"publish":{"issueKey":"alpha#1","refPrefix":"factory/draft-"}}`,
		`{"nativeHierarchy":true,"maxDepth":8,"absoluteMaxDepth":8,"delegation":"direct_manager","personas":[],"ceilingCents":2500}`,
	} {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/factory/alpha/invocations/inv-alpha/native-tree", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer key-alpha")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode < 400 {
			t.Fatalf("accepted %s: %d %s", body, res.StatusCode, got)
		}
	}
}

func TestForbiddenPublishCalls(t *testing.T) {
	for _, raw := range []string{
		"https://example.test/repos/a/b/pulls/1/merge",
		"https://example.test/repos/a/b/issues/1/labels",
		"https://example.test/repos/a/b/pulls/1/reviews",
		"https://example.test/repos/a/b/pulls/1/requested_reviewers",
		"https://example.test/repos/a/b/issues/1/comments",
	} {
		if err := allow(http.MethodPost, raw); err == nil {
			t.Fatal(raw)
		}
	}
	if err := allow(http.MethodPost, "https://example.test/repos/a/b/pulls"); err == nil {
		t.Fatal("github write")
	}
	if err := allow(http.MethodGet, "https://example.test/repos/alpha/one/pulls?state=open"); err != nil {
		t.Fatal(err)
	}
}

func TestDraftPairPrintsLivePass(t *testing.T) {
	code, text, world := driveCase(t, "ok", "defs/alpha", "defs/beta")
	if code != 0 {
		t.Fatal(text)
	}
	for _, url := range []string{
		"draft https://github.com/alpha/one/pull/4",
		"draft https://github.com/beta/two/pull/4",
		"tf live PASS",
	} {
		if !strings.Contains(text, url) {
			t.Fatalf("missing %s in %s", url, text)
		}
	}
	if strings.Count(text, "tf live PASS") != 1 {
		t.Fatal(text)
	}
	assertCeilings(t, world, "alpha", 2501, 2500)
	assertCeilings(t, world, "beta", 2501, 2500)
	if world.sawRepo || world.sawForbidden || world.adminOnCrossRead || world.scopedOnBudget || world.wrongAuth || !world.sawPin || world.sawBytes {
		t.Fatalf("%+v", world.flags())
	}
}

func TestNonDraftNamesThePull(t *testing.T) {
	code, text, world := driveCase(t, "nondraft", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "alpha: pull response is not a draft url=https://github.com/alpha/one/pull/9") {
		t.Fatal(text)
	}
	if world.reserves != 0 || world.sawForbidden {
		t.Fatalf("continued after a non-draft reserves %d forbidden %v", world.reserves, world.sawForbidden)
	}
}

func TestRaisedCeilingIsNotSuccess(t *testing.T) {
	code, text, world := driveCase(t, "raised", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || strings.Contains(text, "draft https://") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "alpha: request ceiling 2501 above definition 2500 was accepted") {
		t.Fatal(text)
	}
	assertCeilings(t, world, "alpha", 2501)
	if world.reserves != 0 {
		t.Fatal("reserve ran")
	}
}

func TestCeilingFollowsTheDefinition(t *testing.T) {
	low := t.TempDir()
	if err := copyDef("defs/alpha", low); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(low, "factory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	body = bytes.ReplaceAll(body, []byte("ceilingCents: 2500"), []byte("ceilingCents: 1800"))
	if err := os.WriteFile(filepath.Join(low, "factory.yaml"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	code, text, world := driveCase(t, "ok", low, "defs/beta")
	if code != 0 {
		t.Fatal(text)
	}
	assertCeilings(t, world, "alpha", 1801, 1800)
	assertCeilings(t, world, "beta", 2501, 2500)
	if strings.Contains(text, "2501 above definition 2500 was accepted") {
		t.Fatal(text)
	}
}

func TestSkippedRunDoesNotPass(t *testing.T) {
	code, text, _ := driveCase(t, "noruns", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "draft https://github.com/alpha/one/pull/4") || !strings.Contains(text, "run alpha->beta FAIL skipped") {
		t.Fatal(text)
	}
}

func TestCrossReadMustBeEmpty(t *testing.T) {
	code, text, _ := driveCase(t, "leak", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "run alpha->beta FAIL status 404") {
		t.Fatal(text)
	}
}

func TestCrossSpendChangeFails(t *testing.T) {
	code, text, _ := driveCase(t, "spend", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "spend alpha->beta FAIL factory_budgets changed") {
		t.Fatal(text)
	}
}

func TestReserveAcceptedFails(t *testing.T) {
	code, text, _ := driveCase(t, "reserveok", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "spend alpha->beta FAIL reserve was accepted") {
		t.Fatal(text)
	}
}

func TestCapMustBeTheDefinition(t *testing.T) {
	code, text, _ := driveCase(t, "badcap", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "spend alpha->beta FAIL cap is not the definition ceiling") {
		t.Fatal(text)
	}
}

func TestEmpty404UsesTheScopedKey(t *testing.T) {
	d := &runner{ctx: context.Background(), in: Inputs{AdminKey: "admin-key"}}
	if err := d.empty404("run alpha->beta", "http://127.0.0.1/unused", "admin-key"); err == nil || !strings.Contains(err.Error(), "actor is the admin key") {
		t.Fatal(err)
	}
	if err := d.empty404("run alpha->beta", "http://127.0.0.1/unused", ""); err == nil || !strings.Contains(err.Error(), "actor is the admin key") {
		t.Fatal(err)
	}
}

type world struct {
	mu               sync.Mutex
	mode             string
	ceilings         map[string][]int64
	caps             map[string]int64
	reserved         map[string]int64
	reserves         int
	sawRepo          bool
	sawForbidden     bool
	adminOnCrossRead bool
	scopedOnBudget   bool
	wrongAuth        bool
	sawPin           bool
	sawBytes         bool
}

func (w *world) flags() map[string]bool {
	return map[string]bool{
		"repo": w.sawRepo, "forbidden": w.sawForbidden,
		"adminCross": w.adminOnCrossRead, "scopedBudget": w.scopedOnBudget,
		"wrongAuth": w.wrongAuth,
		"pin":       w.sawPin,
		"bytes":     w.sawBytes,
	}
}

func driveCase(t *testing.T, mode, defA, defB string) (int, string, *world) {
	t.Helper()
	w := &world{
		mode:     mode,
		ceilings: map[string][]int64{},
		caps:     map[string]int64{},
		reserved: map[string]int64{},
	}
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	chart := t.TempDir()
	in := readyInputs(t, chart, defA, defB)
	in.API = srv.URL
	in.GitHubAPI = srv.URL
	code, text := Drive(context.Background(), in, srv.Client())
	return code, text, w
}

func (w *world) serve(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if strings.Contains(r.URL.Path, "/merge") || strings.Contains(r.URL.Path, "/labels") ||
		strings.Contains(r.URL.Path, "/reviews") || strings.Contains(r.URL.Path, "/comments") ||
		strings.Contains(r.URL.Path, "/requested_reviewers") {
		w.sawForbidden = true
		http.Error(rw, "forbidden call", http.StatusForbidden)
		return
	}
	if strings.Contains(r.URL.Path, "/repos/") && r.Method != http.MethodGet {
		w.sawForbidden = true
		http.Error(rw, "github write", http.StatusForbidden)
		return
	}
	key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	body, _ := io.ReadAll(r.Body)
	switch {
	case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/definition"):
		if key != "admin-key" {
			w.wrongAuth = true
		}
		w.noteCap(body)
		writeJSON(rw, http.StatusOK, map[string]any{"valid": true})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/invocations"):
		name := pathName(r.URL.Path, "/invocations")
		if key != "key-"+name {
			w.wrongAuth = true
		}
		writeJSON(rw, http.StatusCreated, map[string]any{"invocationId": "inv-" + name})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/native-tree"):
		w.native(rw, r.URL.Path, key, body)
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/repos/"):
		if key == "admin-key" {
			w.adminOnCrossRead = true
		}
		w.pulls(rw, r.URL.Path)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/agent/runs":
		if key != "admin-key" {
			w.adminOnCrossRead = true
		}
		if w.mode == "noruns" {
			writeJSON(rw, http.StatusOK, []any{})
			return
		}
		name := r.URL.Query().Get("factory_id")
		writeJSON(rw, http.StatusOK, []map[string]string{{"id": "run-" + name, "factory_id": name}})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/agent/runs/"):
		w.cross(rw, key, strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1/agent/runs/"), "run-"))
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/native-tasks/"):
		w.cross(rw, key, between(r.URL.Path, "/factory/", "/native-tasks/"))
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/tasks/"):
		w.cross(rw, key, between(r.URL.Path, "/factory/", "/tasks/"))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/budget"):
		if key != "admin-key" {
			w.scopedOnBudget = true
			http.Error(rw, "forbidden", http.StatusForbidden)
			return
		}
		name := pathName(r.URL.Path, "/budget")
		capCents := w.caps[name]
		if w.mode == "badcap" {
			capCents = 9999
		}
		writeJSON(rw, http.StatusOK, map[string]any{
			"ceilingCents": capCents, "spentCents": 0, "reservedCents": w.reserved[name],
		})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/budget/reserve"):
		w.reserves++
		name := between(r.URL.Path, "/factory/", "/invocations/")
		if w.mode == "spend" {
			w.reserved[name] = 10
		}
		if w.mode == "reserveok" {
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true})
			return
		}
		http.Error(rw, `{"error":"forbidden"}`, http.StatusForbidden)
	default:
		http.NotFound(rw, r)
	}
}

func (w *world) noteCap(body []byte) {
	var pushed struct {
		Files []struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		} `json:"files"`
	}
	if err := json.Unmarshal(body, &pushed); err != nil {
		return
	}
	for _, f := range pushed.Files {
		if f.Path != "factory.yaml" {
			continue
		}
		re := regexp.MustCompile(`ceilingCents:\s*([0-9]+)`)
		m := re.FindStringSubmatch(f.Content)
		name := regexp.MustCompile(`(?m)^name:\s*(\S+)`).FindStringSubmatch(f.Content)
		if m == nil || name == nil {
			return
		}
		var n int64
		for _, c := range m[1] {
			n = n*10 + int64(c-'0')
		}
		w.caps[name[1]] = n
	}
}

func (w *world) native(rw http.ResponseWriter, path, key string, body []byte) {
	name := between(path, "/factory/", "/invocations/")
	if key != "key-"+name {
		w.wrongAuth = true
	}
	var posted struct {
		Ceiling          int64            `json:"ceilingCents"`
		Publish          map[string]any   `json:"publish"`
		NativeHierarchy  bool             `json:"nativeHierarchy"`
		MaxDepth         int              `json:"maxDepth"`
		AbsoluteMaxDepth int              `json:"absoluteMaxDepth"`
		Delegation       string           `json:"delegation"`
		Personas         []map[string]any `json:"personas"`
	}
	_ = json.Unmarshal(body, &posted)
	if _, ok := posted.Publish["repo"]; ok {
		w.sawRepo = true
	}
	// Same rejections as factoryd: hierarchy off, then an empty roster.
	if !posted.NativeHierarchy {
		http.Error(rw, `{"error":"native hierarchy is off"}`, http.StatusBadRequest)
		return
	}
	if len(posted.Personas) == 0 {
		http.Error(rw, `{"error":"empty roster"}`, http.StatusBadRequest)
		return
	}
	if posted.MaxDepth < 1 || posted.AbsoluteMaxDepth < 1 || posted.Delegation != "direct_manager" {
		http.Error(rw, `{"error":"native tree"}`, http.StatusBadRequest)
		return
	}
	for _, persona := range posted.Personas {
		files, _ := persona["files"].([]any)
		for _, raw := range files {
			file, _ := raw.(map[string]any)
			if blob, _ := file["gitBlob"].(string); blob != "" {
				w.sawPin = true
			}
			if bytes, _ := file["bytes"].(string); bytes != "" {
				w.sawBytes = true
			}
		}
	}
	w.ceilings[name] = append(w.ceilings[name], posted.Ceiling)
	if w.mode == "raised" {
		writeJSON(rw, http.StatusOK, map[string]string{"rootTaskId": "task-" + name})
		return
	}
	if len(w.ceilings[name]) == 1 {
		http.Error(rw, `{"error":"ceiling exceeds factory cap"}`, http.StatusConflict)
		return
	}
	writeJSON(rw, http.StatusOK, map[string]string{"rootTaskId": "task-" + name, "invocationId": "inv-" + name})
}

func (w *world) pulls(rw http.ResponseWriter, path string) {
	owner := between(path, "/repos/", "/")
	name := between(path, "/repos/"+owner+"/", "/pulls")
	draft := true
	number := 4
	if w.mode == "nondraft" && owner == "alpha" {
		draft = false
		number = 9
	}
	writeJSON(rw, http.StatusOK, []map[string]any{{
		"html_url": "https://github.com/" + owner + "/" + name + "/pull/" + itoa(number),
		"draft":    draft,
		"state":    "open",
		"head":     map[string]string{"ref": "factory/draft-tf"},
	}})
}

func (w *world) cross(rw http.ResponseWriter, key, owner string) {
	own := "key-" + owner
	if owner == "alpha" {
		own = "key-alpha"
	}
	if owner == "beta" {
		own = "key-beta"
	}
	if key == "admin-key" || key == own {
		w.adminOnCrossRead = true
		writeJSON(rw, http.StatusOK, map[string]string{"secret": "other-factory-value"})
		return
	}
	if w.mode == "leak" {
		rw.WriteHeader(http.StatusNotFound)
		_, _ = rw.Write([]byte(`{"bytes":"role-bytes"}`))
		return
	}
	rw.WriteHeader(http.StatusNotFound)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

func pathName(path, suffix string) string {
	trimmed := strings.TrimSuffix(path, suffix)
	if i := strings.LastIndex(trimmed, "/"); i >= 0 {
		return trimmed[i+1:]
	}
	return trimmed
}

func between(path, start, end string) string {
	i := strings.Index(path, start)
	if i < 0 {
		return ""
	}
	rest := path[i+len(start):]
	j := strings.Index(rest, end)
	if j < 0 {
		return rest
	}
	return rest[:j]
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func assertCeilings(t *testing.T, w *world, name string, want ...int64) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	got := w.ceilings[name]
	if len(got) != len(want) {
		t.Fatalf("%s ceilings %v want %v", name, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s ceilings %v want %v", name, got, want)
		}
	}
}

func readyInputs(t *testing.T, chart, defA, defB string) Inputs {
	t.Helper()
	return Inputs{
		Cluster:     "tf-cluster",
		Chart:       chart,
		ImageTag:    "1a2b3c4d",
		DefA:        defA,
		DefB:        defB,
		API:         "https://factory.invalid",
		AdminKey:    "admin-key",
		KeyA:        "key-alpha",
		KeyB:        "key-beta",
		GitHubAPI:   "https://github.invalid",
		GitHubToken: "gh-read",
	}
}

func copyDef(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"factory.yaml", "role-pins.json"} {
		body, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dst, name), body, 0o644); err != nil {
			return err
		}
	}
	return nil
}

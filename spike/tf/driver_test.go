package tf

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/definition"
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
	for _, want := range []string{"cluster FAIL missing", "chart FAIL missing", "values FAIL missing", "image tag FAIL empty or latest", "definition A FAIL missing", "definition B FAIL missing"} {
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
		if !strings.Contains(joined, "-f "+in.Values) {
			t.Fatalf("values missing in %s", joined)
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
	for _, mark := range []string{"factory.acme.internal", "acme-factory", "login.acme.com"} {
		err := Execute(context.Background(), in, func(_ context.Context, argv []string) ([]byte, error) {
			if argv[1] == "upgrade" {
				t.Fatal("install ran")
			}
			return []byte(mark), nil
		})
		if err == nil || !strings.Contains(err.Error(), mark) {
			t.Fatalf("%s: %v", mark, err)
		}
	}
}

func TestMissingValuesDoNotInstall(t *testing.T) {
	chart := t.TempDir()
	in := readyInputs(t, chart, "defs/alpha", "defs/beta")
	called := false
	run := func(context.Context, []string) ([]byte, error) {
		called = true
		return nil, nil
	}
	in.Values = ""
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "values FAIL missing") {
		t.Fatalf("%v", err)
	}
	if err := Execute(context.Background(), in, run); err == nil || called {
		t.Fatalf("err %v called %v", err, called)
	}
	in.Values = filepath.Join(t.TempDir(), "missing.yaml")
	called = false
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "values FAIL missing") {
		t.Fatalf("%v", err)
	}
	empty := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	in.Values = empty
	if err := Execute(context.Background(), in, run); err == nil || called {
		t.Fatalf("empty values err %v called %v", err, called)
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
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld("ok")
	w.attach(plan)
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	good, err := treeBody(plan.A, plan.A.Ceiling)
	if err != nil {
		t.Fatal(err)
	}
	var posted map[string]any
	if err := json.Unmarshal(good, &posted); err != nil {
		t.Fatal(err)
	}
	posted["nativeHierarchy"] = false
	off, err := json.Marshal(posted)
	if err != nil {
		t.Fatal(err)
	}
	posted["nativeHierarchy"] = true
	posted["personas"] = []any{}
	empty, err := json.Marshal(posted)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		body string
		want string
	}{
		{string(off), "native hierarchy is off"},
		{string(empty), "empty roster"},
	} {
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/factory/alpha/invocations/inv-alpha/native-tree", strings.NewReader(tc.body))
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
		if res.StatusCode < 400 || !strings.Contains(string(got), tc.want) {
			t.Fatalf("want %q got %d %s", tc.want, res.StatusCode, got)
		}
	}
}

func TestAttestRejectsMissingRoleBytes(t *testing.T) {
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	w := newWorld("ok")
	w.attach(plan)
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	body, err := treeBody(plan.A, plan.A.Ceiling)
	if err != nil {
		t.Fatal(err)
	}
	var posted map[string]any
	if err := json.Unmarshal(body, &posted); err != nil {
		t.Fatal(err)
	}
	personas, _ := posted["personas"].([]any)
	for _, raw := range personas {
		persona, _ := raw.(map[string]any)
		files, _ := persona["files"].([]any)
		for _, fileRaw := range files {
			file, _ := fileRaw.(map[string]any)
			delete(file, "bytes")
		}
	}
	stripped, err := json.Marshal(posted)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/factory/alpha/invocations/inv-alpha/native-tree", bytes.NewReader(stripped))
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
	if res.StatusCode < 400 || !strings.Contains(string(got), "byte mismatch") {
		t.Fatalf("attest %d %s", res.StatusCode, got)
	}
}

func TestDraftAppearsAfterTheFirstList(t *testing.T) {
	code, text, _ := driveCase(t, "later", "defs/alpha", "defs/beta")
	if code != 0 || !strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
}

func TestDraftWaitTimesOut(t *testing.T) {
	code, text, _ := driveCase(t, "timeout", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "draft wait timed out") {
		t.Fatal(text)
	}
}

func TestSpendOverCapDoesNotPass(t *testing.T) {
	code, text, _ := driveCase(t, "overspend", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "counted spend exceeds the definition ceiling") {
		t.Fatal(text)
	}
}

func TestCrossReserve500DoesNotPass(t *testing.T) {
	code, text, _ := driveCase(t, "reserve500", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "reserve status 500") {
		t.Fatal(text)
	}
}

func TestRegisterInvalidDoesNotPass(t *testing.T) {
	for _, mode := range []string{"invalid", "unpublished"} {
		code, text, _ := driveCase(t, mode, "defs/alpha", "defs/beta")
		if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "register status 200") {
			t.Fatalf("%s: %s", mode, text)
		}
	}
}

func TestCeilingFilterRejectsOtherFailures(t *testing.T) {
	for _, mode := range []string{"probe409", "probedetail"} {
		code, text, _ := driveCase(t, mode, "defs/alpha", "defs/beta")
		if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "ceiling probe was not the factory rejection") {
			t.Fatalf("%s: %s", mode, text)
		}
	}
}

func TestUnrelatedCeiling500DoesNotPass(t *testing.T) {
	code, text, _ := driveCase(t, "probe500", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "open at the definition ceiling failed") {
		t.Fatal(text)
	}
}

func TestCeilingProbeQueuedDoesNotPass(t *testing.T) {
	code, text, _ := driveCase(t, "probequeued", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "was queued") {
		t.Fatal(text)
	}
}

func TestRegisterGenerationZeroFailsClosed(t *testing.T) {
	w := newWorld("ok")
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	req, err := http.NewRequest(http.MethodPut, srv.URL+"/api/v1/factory/alpha/definition", strings.NewReader(`{"generation":0,"files":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer admin-key")
	res, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	var pushed struct {
		Valid     bool  `json:"valid"`
		Published int64 `json:"published_generation"`
	}
	if err := json.Unmarshal(got, &pushed); err != nil || pushed.Valid || pushed.Published != 0 {
		t.Fatalf("generation 0: %s", got)
	}
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	w.attach(plan)
	in.API = srv.URL
	d := &runner{ctx: context.Background(), client: srv.Client(), in: in, plan: plan, redact: []string{in.AdminKey}}
	// The fixture rejects generation 0 the way factoryd does. A driver that
	// still sent 0 would fail this register.
	if err := d.register(); err != nil {
		t.Fatal(err)
	}
}

func TestDraftFlipAfterIsolationDoesNotPass(t *testing.T) {
	code, text, _ := driveCase(t, "flip", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "pull response is not a draft") {
		t.Fatal(text)
	}
	if !strings.Contains(text, "draft https://github.com/alpha/one/pull/4") {
		t.Fatal(text)
	}
}

func TestPinMismatchFailsClosed(t *testing.T) {
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	if err := os.WriteFile(filepath.Join(in.RoleA, "roles/lead/ROLE.md"), []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Plan(in); err == nil || !strings.Contains(err.Error(), "definition A FAIL role pins do not match the checkout") {
		t.Fatalf("%v", err)
	}
}

func TestRolloutFailureDoesNotDrive(t *testing.T) {
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	t.Cleanup(srv.Close)
	in.API = srv.URL
	in.GitHubAPI = srv.URL
	code, text := Live(context.Background(), in, func(_ context.Context, argv []string) ([]byte, error) {
		if argv[0] == "kubectl" {
			return []byte("rollout failed"), fmt.Errorf("rollout")
		}
		if len(argv) > 1 && argv[1] == "template" {
			return []byte("image: ghcr.io/polds/factoryd:1a2b3c4d\n"), nil
		}
		return nil, nil
	})
	if code == 0 || called || !strings.Contains(text, "rollout:") || strings.Contains(text, "tf live PASS") {
		t.Fatalf("code %d called %v\n%s", code, called, text)
	}
}

func TestEmpty404SkippedDoesNotPass(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	url := srv.URL
	srv.Close()
	d := &runner{ctx: context.Background(), client: srv.Client(), in: Inputs{AdminKey: "admin-key"}}
	err := d.empty404("run alpha->beta", url+"/api/v1/agent/runs/run-beta", "key-alpha")
	if err == nil || !strings.Contains(err.Error(), "FAIL skipped") {
		t.Fatal(err)
	}
}

func TestTruncatedCrossReadDoesNotPass(t *testing.T) {
	w := newWorld("ok")
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/secrets") && strings.HasPrefix(r.Header.Get("Authorization"), "Bearer key-") {
			hj, ok := rw.(http.Hijacker)
			if !ok {
				t.Error("hijack")
				return
			}
			conn, buf, err := hj.Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = buf.WriteString("HTTP/1.1 404 Not Found\r\nContent-Length: 64\r\n\r\n{\"name\":\"OTHER")
			_ = buf.Flush()
			_ = conn.Close()
			return
		}
		w.serve(rw, r)
	}))
	t.Cleanup(srv.Close)
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	w.attach(plan)
	in.API = srv.URL
	in.GitHubAPI = srv.URL
	code, text := Drive(context.Background(), in, srv.Client())
	if code == 0 || strings.Contains(text, "tf live PASS") || !strings.Contains(text, "FAIL skipped") {
		t.Fatal(text)
	}
}

func TestForeignNextLinkDoesNotSendTheToken(t *testing.T) {
	var sawAuth bool
	foreign := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			sawAuth = true
		}
		writeJSON(rw, http.StatusOK, []any{})
	}))
	t.Cleanup(foreign.Close)
	w := newWorld("foreign")
	w.foreign = foreign.URL
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	in := readyInputs(t, t.TempDir(), "defs/alpha", "defs/beta")
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	w.attach(plan)
	in.API = srv.URL
	in.GitHubAPI = srv.URL
	code, text := Drive(context.Background(), in, srv.Client())
	if code == 0 || strings.Contains(text, "tf live PASS") || sawAuth {
		t.Fatalf("code %d auth %v\n%s", code, sawAuth, text)
	}
}

func TestLargePullPageStillFindsTheDraft(t *testing.T) {
	code, text, _ := driveCase(t, "big", "defs/alpha", "defs/beta")
	if code != 0 || !strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
}

func TestOversizedResponsesFailClosed(t *testing.T) {
	code, text, _ := driveCase(t, "huge", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	code, text, _ = driveCase(t, "oversize", "defs/alpha", "defs/beta")
	if code == 0 || strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
}

func TestPullListFollowsTheNextLink(t *testing.T) {
	code, text, world := driveCase(t, "page", "defs/alpha", "defs/beta")
	if code != 0 || !strings.Contains(text, "tf live PASS") {
		t.Fatal(text)
	}
	if world.pullPages < 2 {
		t.Fatalf("pages %d", world.pullPages)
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
	if world.sawRepo || world.sawForbidden || world.adminOnCrossRead || world.scopedOnBudget || world.wrongAuth || !world.sawPin || !world.sawBytes || world.activated != 2 || world.generation != 1 {
		t.Fatalf("%+v activated %d generation %d", world.flags(), world.activated, world.generation)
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
	if !strings.Contains(text, "spend alpha->beta FAIL reserve status 200") {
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
	activated        int
	pullPages        int
	generation       int64
	foreign          string
	pullCalls        map[string]int
	roles            map[string]roleAttest
	trees            map[string][]api.NativeTreeView
}

type roleAttest struct {
	dir    string
	commit string
	layout definition.RoleLayout
}

func newWorld(mode string) *world {
	return &world{
		mode: mode, ceilings: map[string][]int64{}, caps: map[string]int64{},
		reserved: map[string]int64{}, pullCalls: map[string]int{},
		roles: map[string]roleAttest{}, trees: map[string][]api.NativeTreeView{},
	}
}

func (w *world) attach(plan layout) {
	w.roles[plan.A.Name] = roleAttest{dir: plan.A.RoleDir, commit: plan.A.Tree.SourceCommit, layout: plan.A.Layout}
	w.roles[plan.B.Name] = roleAttest{dir: plan.B.RoleDir, commit: plan.B.Tree.SourceCommit, layout: plan.B.Layout}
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
	w := newWorld(mode)
	srv := httptest.NewServer(http.HandlerFunc(w.serve))
	t.Cleanup(srv.Close)
	chart := t.TempDir()
	in := readyInputs(t, chart, defA, defB)
	plan, err := Plan(in)
	if err != nil {
		t.Fatal(err)
	}
	w.attach(plan)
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
		var pushed struct {
			Generation int64 `json:"generation"`
		}
		_ = json.Unmarshal(body, &pushed)
		w.generation = pushed.Generation
		if pushed.Generation < 1 || w.mode == "invalid" {
			writeJSON(rw, http.StatusOK, map[string]any{"valid": false, "published_generation": 0})
			return
		}
		if w.mode == "unpublished" {
			writeJSON(rw, http.StatusOK, map[string]any{"valid": true, "published_generation": 0})
			return
		}
		w.noteCap(body)
		writeJSON(rw, http.StatusOK, map[string]any{"valid": true, "published_generation": pushed.Generation})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/invocations"):
		name := pathName(r.URL.Path, "/invocations")
		if key != "key-"+name {
			w.wrongAuth = true
		}
		writeJSON(rw, http.StatusCreated, map[string]any{"invocationId": "inv-" + name})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/native-tree"):
		w.native(rw, r.URL.Path, key, body)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/native-trees"):
		name := pathName(r.URL.Path, "/native-trees")
		writeJSON(rw, http.StatusOK, w.trees[name])
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/activate"):
		w.activated++
		writeJSON(rw, http.StatusOK, map[string]string{"id": "act"})
	case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/repos/"):
		if key == "admin-key" {
			w.adminOnCrossRead = true
		}
		w.pulls(rw, r)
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
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/secrets"):
		w.cross(rw, key, pathName(r.URL.Path, "/secrets"))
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
		spent := int64(0)
		if w.mode == "overspend" {
			spent = 2501
		}
		if w.mode == "oversize" {
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write(bytes.Repeat([]byte("a"), apiReadCap+1))
			return
		}
		writeJSON(rw, http.StatusOK, map[string]any{
			"ceilingCents": capCents, "spentCents": spent, "reservedCents": w.reserved[name],
		})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/budget/reserve"):
		w.reserves++
		var posted struct {
			ScopeIDs []string `json:"scopeIds"`
		}
		_ = json.Unmarshal(body, &posted)
		if len(posted.ScopeIDs) == 0 {
			http.Error(rw, `{"error":"reservation"}`, http.StatusBadRequest)
			return
		}
		name := between(r.URL.Path, "/factory/", "/invocations/")
		if w.mode == "spend" {
			w.reserved[name] = 10
		}
		if w.mode == "reserveok" {
			writeJSON(rw, http.StatusOK, map[string]any{"ok": true})
			return
		}
		if w.mode == "reserve500" {
			http.Error(rw, `{"detail":"internal error"}`, http.StatusInternalServerError)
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
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var posted api.NativeTreeRequest
	if err := dec.Decode(&posted); err != nil {
		http.Error(rw, `{"detail":"input_invalid"}`, http.StatusBadRequest)
		return
	}
	if posted.Publish != nil && posted.Publish.IssueKey == "" {
		w.sawRepo = true
	}
	if !posted.NativeHierarchy {
		http.Error(rw, `{"error":"native hierarchy is off"}`, http.StatusBadRequest)
		return
	}
	tree := definition.NativeTree{
		NativeHierarchy: posted.NativeHierarchy, Personas: wirePersonas(posted.Personas),
		MaxDepth: posted.MaxDepth, AbsoluteMaxDepth: posted.AbsoluteMaxDepth,
		AllowAncestorShortcut: posted.AllowAncestorShortcut, Delegation: posted.Delegation,
		Synthetic: posted.Synthetic, SourceCommit: posted.SourceCommit,
		RosterSHA256: posted.RosterSHA256, RosterGitBlob: posted.RosterGitBlob, BundleMode: posted.BundleMode,
	}
	if _, err := definition.ValidateNativeTree(tree); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	role := w.roles[name]
	if err := definition.AttestRoleSource(context.Background(), role.dir, role.commit, tree, role.layout); err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return
	}
	for _, persona := range posted.Personas {
		for _, file := range persona.Files {
			if file.GitBlob != "" {
				w.sawPin = true
			}
			if len(file.Bytes) > 0 {
				w.sawBytes = true
			}
		}
	}
	w.ceilings[name] = append(w.ceilings[name], posted.CeilingCents)
	inv := between(path, "/invocations/", "/native-tree")
	if w.mode == "probe500" {
		writeJSON(rw, http.StatusInternalServerError, map[string]any{"status": 500, "detail": "internal error"})
		return
	}
	if w.mode == "probe409" && posted.CeilingCents > w.caps[name] {
		writeJSON(rw, http.StatusConflict, map[string]any{"status": 409, "detail": "internal error"})
		return
	}
	if w.mode == "probedetail" && posted.CeilingCents > w.caps[name] {
		writeJSON(rw, http.StatusInternalServerError, map[string]any{"status": 500, "detail": "database unavailable"})
		return
	}
	if w.mode != "raised" && posted.CeilingCents > w.caps[name] {
		if w.mode == "probequeued" {
			w.trees[name] = append(w.trees[name], api.NativeTreeView{InvocationID: inv})
		}
		writeJSON(rw, http.StatusInternalServerError, map[string]any{"status": 500, "detail": "internal error"})
		return
	}
	w.trees[name] = append(w.trees[name], api.NativeTreeView{InvocationID: inv})
	writeJSON(rw, http.StatusOK, map[string]string{"rootTaskId": "task-" + name, "invocationId": inv})
}

func wirePersonas(in []api.NativePersona) []definition.NativePersona {
	out := make([]definition.NativePersona, len(in))
	for i, persona := range in {
		files := make([]definition.RoleFile, len(persona.Files))
		for j, file := range persona.Files {
			files[j] = definition.RoleFile{Name: file.Name, SHA256: file.SHA256, GitBlob: file.GitBlob, Bytes: append([]byte{}, file.Bytes...)}
		}
		out[i] = definition.NativePersona{
			Name: persona.Name, ReportsTo: persona.ReportsTo, SpawnableBy: persona.SpawnableBy,
			Role: persona.Role, SourceReportsTo: persona.SourceReportsTo, Files: files,
		}
	}
	return out
}

func (w *world) pulls(rw http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	owner := between(path, "/repos/", "/")
	name := between(path, "/repos/"+owner+"/", "/pulls")
	w.pullPages++
	w.pullCalls[owner]++
	if w.mode == "timeout" || (w.mode == "later" && w.pullCalls[owner] == 1) {
		writeJSON(rw, http.StatusOK, []any{})
		return
	}
	if w.mode == "foreign" {
		rw.Header().Set("Link", `<`+w.foreign+r.URL.Path+`?page=2>; rel="next"`)
		writeJSON(rw, http.StatusOK, []any{})
		return
	}
	if w.mode == "huge" {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = rw.Write([]byte("["))
		_, _ = rw.Write(bytes.Repeat([]byte(" "), githubReadCap))
		_, _ = rw.Write([]byte("]"))
		return
	}
	if w.mode == "big" {
		pad := strings.Repeat("x", (1<<20)+1024)
		writeJSON(rw, http.StatusOK, []map[string]any{{
			"html_url": "https://github.com/" + owner + "/" + name + "/pull/4",
			"draft":    true,
			"state":    "open",
			"head":     map[string]string{"ref": "factory/draft-tf"},
			"pad":      pad,
		}})
		return
	}
	if w.mode == "page" && r.URL.Query().Get("page") == "" {
		rw.Header().Set("Link", `<`+"http://"+r.Host+r.URL.Path+`?state=open&per_page=100&page=2>; rel="next"`)
		writeJSON(rw, http.StatusOK, []any{})
		return
	}
	draft := true
	number := 4
	if w.mode == "nondraft" && owner == "alpha" {
		draft = false
		number = 9
	}
	if w.mode == "flip" && w.pullCalls[owner] > 1 {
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
	a, roleA := materialize(t, defA)
	b, roleB := materialize(t, defB)
	values := filepath.Join(t.TempDir(), "values.yaml")
	if err := os.WriteFile(values, []byte("global:\n  image:\n    registry: ghcr.io/polds\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return Inputs{
		Values:      values,
		Cluster:     "tf-cluster",
		Chart:       chart,
		ImageTag:    "1a2b3c4d",
		DefA:        a,
		DefB:        b,
		API:         "https://factory.invalid",
		AdminKey:    "admin-key",
		KeyA:        "key-alpha",
		KeyB:        "key-beta",
		GitHubAPI:   "https://github.invalid",
		GitHubToken: "gh-read",
		RoleA:       roleA,
		RoleB:       roleB,
		DraftWait:   "2s",
	}
}

func materialize(t *testing.T, src string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := copyDef(src, dir); err != nil {
		t.Fatal(err)
	}
	tree, diags := definition.LoadDir(dir)
	if tree == nil {
		t.Fatalf("definition %v", diags)
	}
	role := t.TempDir()
	f := tree.Factory
	var roster strings.Builder
	roster.WriteString("agents:\n")
	for _, seat := range f.Native.Seats {
		fmt.Fprintf(&roster, "  - slug: %s\n    role: %s\n", seat, seat)
		if seat != f.Native.Root {
			manager := f.Native.Root
			if seat == f.Native.Reviewer {
				manager = f.Native.Implementer
			}
			fmt.Fprintf(&roster, "    reports_to: %s\n", manager)
		}
	}
	if err := os.WriteFile(filepath.Join(role, f.RoleSource.Roster.Path), []byte(roster.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	blobs := map[string]string{}
	sums := map[string]string{}
	record := func(rel string, body []byte) {
		blobs[rel] = blobID(body)
		sum := sha256.Sum256(body)
		sums[rel] = hex.EncodeToString(sum[:])
	}
	record(f.RoleSource.Roster.Path, []byte(roster.String()))
	for _, seat := range f.Native.Seats {
		for _, file := range f.RoleSource.Seats.Files {
			rel := strings.ReplaceAll(strings.ReplaceAll(f.RoleSource.Seats.PathTemplate, "{slug}", seat), "{file}", file)
			body := []byte("seat " + seat + " " + file + "\n")
			if err := os.MkdirAll(filepath.Dir(filepath.Join(role, rel)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(role, rel), body, 0o644); err != nil {
				t.Fatal(err)
			}
			record(rel, body)
		}
	}
	git(t, role, "init")
	git(t, role, "add", ".")
	git(t, role, "commit", "-m", "roles")
	commit := strings.TrimSpace(git(t, role, "rev-parse", "HEAD"))
	raw, err := json.Marshal(map[string]any{"commit": commit, "blobs": blobs, "sha256": sums})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "role-pins.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, role
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=tf", "GIT_AUTHOR_EMAIL=tf@example.test",
		"GIT_COMMITTER_NAME=tf", "GIT_COMMITTER_EMAIL=tf@example.test",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %s", strings.Join(args, " "), out)
	}
	return string(out)
}

func blobID(body []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(body))
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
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

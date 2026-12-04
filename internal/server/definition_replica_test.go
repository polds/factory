package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/client"
	"github.com/polds/factory/internal/store"
)

func TestSharedDefinitionReplicas(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	a := boot(t, bootOpts{
		definition: func(t *testing.T) string { return t.TempDir() },
		configure: func(cfg *Config) {
			cfg.DefinitionSource = "api"
			appMode(t)(cfg)
		},
	})
	b := openReplica(t, a)
	alpha := namedFactoryFiles("alpha", "from-a")
	beta := namedFactoryFiles("beta", "from-b")

	push := func(env *env, name string, files []api.DefinitionFile) {
		t.Helper()
		got, err := env.factoryClient().PushDefinition(context.Background(), name, api.DefinitionPushRequest{
			Generation: 1,
			Files:      files,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !got.Valid || got.PublishedGeneration != 1 {
			t.Fatalf("push %s %+v", name, got)
		}
	}
	assertFiles := func(env *env, name string, files []api.DefinitionFile) {
		t.Helper()
		view, err := env.factoryClient().GetDefinition(context.Background(), name)
		if err != nil {
			direct, directErr := env.srv.Definition(context.Background(), name)
			t.Fatalf("get %s: %v (direct %v %+v)", name, err, directErr, direct.Source)
		}
		if fileSig(view.Files) != fileSig(servedOf(files)) {
			t.Fatalf("%s files %s", name, fileSig(view.Files))
		}
	}

	push(a, "alpha", alpha)
	assertFiles(b, "alpha", alpha)
	push(b, "beta", beta)
	assertFiles(a, "beta", beta)
	assertFiles(b, "alpha", alpha)

	t.Run("stop a", func(t *testing.T) {
		if err := a.srv.Close(); err != nil {
			t.Fatal(err)
		}
		assertFiles(b, "alpha", alpha)
		assertFiles(b, "beta", beta)
	})
}

func TestSharedDefinitionReplicaStopOther(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	a := boot(t, bootOpts{
		definition: func(t *testing.T) string { return t.TempDir() },
		configure: func(cfg *Config) {
			cfg.DefinitionSource = "api"
			appMode(t)(cfg)
		},
	})
	b := openReplica(t, a)
	files := namedFactoryFiles("alpha", "from-b")
	if _, err := b.factoryClient().PushDefinition(context.Background(), "alpha", api.DefinitionPushRequest{
		Generation: 1,
		Files:      files,
	}); err != nil {
		t.Fatal(err)
	}
	if err := b.srv.Close(); err != nil {
		t.Fatal(err)
	}
	view, err := a.factoryClient().GetDefinition(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if fileSig(view.Files) != fileSig(servedOf(files)) {
		t.Fatalf("survivor files %s", fileSig(view.Files))
	}
}

func TestGitPollerIsolatesFactories(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	cloner := newURLCloner()
	env := boot(t, bootOpts{
		gitURL:      "https://process.example/default.git",
		gitRef:      "main",
		gitInterval: 15 * time.Millisecond,
		gitCloner:   cloner,
		configure: func(cfg *Config) {
			cfg.DefinitionGitProductionRef = "main"
			appMode(t)(cfg)
		},
	})
	b := openReplica(t, env)

	alphaURL := "https://alpha.example/alpha.git"
	betaURL := "https://beta.example/beta.git"
	gammaURL := "https://gamma.example/missing.git"
	alpha := namedFactoryFiles("alpha", "alpha-1")
	beta := namedFactoryFiles("beta", "beta-1")
	gamma := namedFactoryFiles("gamma", "gamma-1")
	applyGit(t, env, "alpha", alphaURL, "main", "main", alpha)
	applyGit(t, env, "beta", betaURL, "main", "main", beta)
	applyGit(t, env, "gamma", gammaURL, "main", "main", gamma)
	cloner.set(betaURL, "beta-sha-1", beta)

	beforeAlpha := appliedDigest(t, env, "alpha")
	beforeBeta := appliedDigest(t, env, "beta")
	beforeGamma := appliedDigest(t, env, "gamma")
	if beforeAlpha == "" || beforeAlpha == beforeBeta {
		t.Fatalf("digests alpha %s beta %s", beforeAlpha, beforeBeta)
	}

	// Gamma's remote is absent. The poller must not borrow the process URL
	// or beta's remote, and the applied tree stays.
	env.srv.pokeDef()
	b.srv.pokeDef()
	waitForClone(t, cloner, gammaURL)
	if got := appliedDigest(t, b, "gamma"); got != beforeGamma {
		t.Fatalf("missing remote changed gamma %s -> %s", beforeGamma, got)
	}
	view, err := b.factoryClient().GetDefinition(context.Background(), "gamma")
	if err != nil {
		t.Fatal(err)
	}
	if fileSig(view.Files) != fileSig(servedOf(gamma)) {
		t.Fatal("missing remote replaced gamma's files")
	}

	next := namedFactoryFiles("alpha", "alpha-2")
	cloner.set(alphaURL, "alpha-sha-2", next)
	waitDigest(t, b, "alpha", beforeAlpha)
	if got := appliedDigest(t, env, "beta"); got != beforeBeta {
		t.Fatalf("beta digest changed %s -> %s", beforeBeta, got)
	}
	if got := appliedDigest(t, b, "gamma"); got != beforeGamma {
		t.Fatalf("gamma digest changed %s -> %s", beforeGamma, got)
	}
	view, err = env.factoryClient().GetDefinition(context.Background(), "alpha")
	if err != nil {
		t.Fatal(err)
	}
	if fileSig(view.Files) != fileSig(servedOf(next)) {
		t.Fatal("alpha did not reload from its remote")
	}
	for _, url := range cloner.urls() {
		if url == alphaURL || url == betaURL || url == gammaURL || url == "https://process.example/default.git" {
			continue
		}
		t.Fatalf("poller cloned unexpected url %s", url)
	}

	// A non-production ref and an invalid tree leave the last applied digest.
	applyGit(t, env, "delta", "https://delta.example/delta.git", "topic", "main", namedFactoryFiles("delta", "delta-1"))
	deltaBefore := appliedDigest(t, env, "delta")
	cloner.set("https://delta.example/delta.git", "delta-sha", namedFactoryFiles("delta", "delta-topic"))
	env.srv.pokeDef()
	waitForClone(t, cloner, "https://delta.example/delta.git")
	if got := appliedDigest(t, b, "delta"); got != deltaBefore {
		t.Fatalf("non-production ref applied %s -> %s", deltaBefore, got)
	}
	reloaded := appliedDigest(t, b, "alpha")
	if reloaded == beforeAlpha {
		t.Fatal("alpha digest did not advance")
	}
	calls := cloner.count(alphaURL)
	cloner.set(alphaURL, "alpha-sha-bad", []api.DefinitionFile{{
		Path:    "factory.yaml",
		Content: "name: alpha\nnotAKey: true\n",
	}})
	env.srv.pokeDef()
	b.srv.pokeDef()
	deadline := time.Now().Add(8 * time.Second)
	for cloner.count(alphaURL) <= calls && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if cloner.count(alphaURL) <= calls {
		t.Fatal("invalid commit was not polled")
	}
	// The handler runs after Clone returns. Give it time to apply, and
	// fail if the invalid tree ever becomes the applied digest.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if got := appliedDigest(t, env, "alpha"); got != reloaded {
			t.Fatalf("invalid commit replaced alpha %s -> %s", reloaded, got)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := appliedDigest(t, env, "beta"); got != beforeBeta {
		t.Fatalf("beta changed after alpha's invalid commit %s", got)
	}
}

func TestDefinitionSourceCopiedOnce(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{
		gitURL:      "https://process.example/default.git",
		gitRef:      "main",
		gitInterval: time.Hour,
		gitCloner:   errClone{},
		configure: func(cfg *Config) {
			cfg.DefinitionGitProductionRef = "main"
			appMode(t)(cfg)
		},
	})
	snap, err := env.srv.store.ReadAppliedSnapshot(context.Background(), "m2")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Source.Kind != store.SourceGit || snap.Source.GitURL != "https://process.example/default.git" || snap.Source.GitRef != "main" || snap.Source.ProductionRef != "main" {
		t.Fatalf("copied source %+v", snap.Source)
	}
	env.srv.cfg.DefinitionGitURL = "https://process.example/changed.git"
	env.srv.cfg.DefinitionGitRef = "other"
	code, raw := env.authed(t, http.MethodPost, "/api/v1/factory/m2/definition:apply", "")
	if code != http.StatusOK {
		t.Fatalf("reapply %d %s", code, raw)
	}
	snap, err = env.srv.store.ReadAppliedSnapshot(context.Background(), "m2")
	if err != nil {
		t.Fatal(err)
	}
	if snap.Source.GitURL != "https://process.example/default.git" || snap.Source.GitRef != "main" {
		t.Fatalf("later process env replaced the source %+v", snap.Source)
	}

	alpha := namedFactoryFiles("alpha", "alpha-1")
	applyGit(t, env, "alpha", "https://alpha.example/alpha.git", "main", "main", alpha)
	before := appliedDigest(t, env, "alpha")
	body := gitApplyBody(t, "https://beta.example/beta.git", "main", "main", alpha)
	code, raw = env.authed(t, http.MethodPost, "/api/v1/factory/alpha/definition:apply", body)
	if code != http.StatusConflict || !strings.Contains(string(raw), "factory definition source is fixed") {
		t.Fatalf("second source %d %s", code, raw)
	}
	if got := appliedDigest(t, env, "alpha"); got != before {
		t.Fatalf("second source wrote %s -> %s", before, got)
	}
	filesBefore := treeDigest(t, env.srv.cfg.DefinitionPath)
	_, err = env.factoryClient().PushDefinition(context.Background(), "alpha", api.DefinitionPushRequest{
		Generation: 1,
		Files:      namedFactoryFiles("alpha", "put"),
	})
	if !errors.Is(err, client.ErrGitBackedFactory) {
		t.Fatalf("put err %v", err)
	}
	if got := appliedDigest(t, env, "alpha"); got != before {
		t.Fatalf("put wrote the database %s -> %s", before, got)
	}
	if got := treeDigest(t, env.srv.cfg.DefinitionPath); got != filesBefore {
		t.Fatal("put wrote the boot tree")
	}

	code, raw = env.authed(t, http.MethodPost, "/api/v1/factory/missing/definition:apply", gitApplyBody(t, "", "main", "main", namedFactoryFiles("missing", "x")))
	if code != http.StatusBadRequest {
		t.Fatalf("invalid source %d %s", code, raw)
	}
}

func TestPatModeStillRefusesSecondFactory(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{configure: func(cfg *Config) {
		cfg.DefinitionSource = "api"
	}})
	before := appliedDigest(t, env, "m2")
	_, err := env.srv.PublishDefinition(context.Background(), "beta", api.DefinitionPushRequest{
		Generation: 1,
		Files:      namedFactoryFiles("beta", "two"),
	})
	if err == nil || !strings.Contains(err.Error(), "FACTORY_GITHUB_TOKEN_MODE=pat refuses a second factory") {
		t.Fatalf("pat mode err %v", err)
	}
	if _, err := env.srv.store.GetFactory(context.Background(), "beta"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("beta err %v", err)
	}
	if got := appliedDigest(t, env, "m2"); got != before {
		t.Fatalf("pat refusal changed the first factory %s -> %s", before, got)
	}
}

func TestApplySkipsGitMetadata(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{})
	dir := env.srv.cfg.DefinitionPath
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("DIRC\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := env.srv.publishDirectory(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	view, err := env.srv.Definition(context.Background(), "m2")
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range view.Files {
		if strings.HasPrefix(file.Path, ".git") {
			t.Fatalf("served git metadata %s", file.Path)
		}
	}
	if len(view.Files) == 0 {
		t.Fatal("served no definition files")
	}
}

func TestDefinitionReadFailsClosedWithoutDatabase(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{})
	env.srv.setAPIServed(9, []api.DefinitionFile{{
		Path:    "factory.yaml",
		Content: "name: m2\nmemory-only-tree\n",
	}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	view, err := env.srv.Definition(ctx, "m2")
	if err == nil {
		t.Fatalf("served %+v from memory", view.Files)
	}
	if strings.Contains(fileSig(view.Files), "memory-only-tree") {
		t.Fatal("memory copy was served")
	}
}

func TestOperatorReplicasRequireSharedStore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	base := Config{
		DatabaseURL:    "postgres://127.0.0.1:1/factory?sslmode=disable",
		APIKey:         "k",
		WorkerAPIKey:   "w",
		DefinitionPath: t.TempDir(),
	}
	refused := func(cfg Config) {
		t.Helper()
		_, err := Open(ctx, cfg)
		if err == nil || !strings.Contains(err.Error(), "operator.enabled needs controlPlane.replicas=1 (API-backed definitions are per pod)") {
			t.Fatalf("config %+v err %v", cfg.DefinitionStore, err)
		}
	}
	allowed := func(cfg Config) {
		t.Helper()
		_, err := Open(ctx, cfg)
		if err != nil && strings.Contains(err.Error(), "controlPlane.replicas=1") {
			t.Fatal(err)
		}
	}
	podAPI := base
	podAPI.DefinitionSource = "api"
	podAPI.DefinitionStore = "pod"
	podAPI.ControlPlaneReplicas = 2
	refused(podAPI)
	podAuto := podAPI
	podAuto.ControlPlaneReplicas = 1
	podAuto.ControlPlaneAutoscaling = true
	refused(podAuto)
	podOne := podAPI
	podOne.ControlPlaneReplicas = 1
	podOne.ControlPlaneAutoscaling = false
	allowed(podOne)
	shared := podAPI
	shared.DefinitionStore = "shared"
	shared.ControlPlaneReplicas = 2
	shared.ControlPlaneAutoscaling = false
	allowed(shared)
	chart := base
	chart.DefinitionStore = "pod"
	chart.ControlPlaneReplicas = 2
	allowed(chart)
}

func openReplica(t *testing.T, primary *env) *env {
	t.Helper()
	cfg := primary.srv.cfg
	cfg.DefinitionPath = t.TempDir()
	logs := &syncLog{}
	cfg.Log = newTestLogger(logs)
	srv, err := Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	srv.cfg.TaskServerURL = ts.URL
	return &env{
		t: t, srv: srv, base: ts.URL, apiKey: cfg.APIKey, workerKey: cfg.WorkerAPIKey, logs: logs,
	}
}

func namedFactoryFiles(name, mark string) []api.DefinitionFile {
	files := m2Files(mark)
	files[0].Content = strings.Replace(files[0].Content, "name: m2\n", "name: "+name+"\n", 1)
	return files
}

func applyGit(t *testing.T, env *env, name, url, ref, production string, files []api.DefinitionFile) {
	t.Helper()
	code, raw := env.authed(t, http.MethodPost, "/api/v1/factory/"+name+"/definition:apply", gitApplyBody(t, url, ref, production, files))
	if code != http.StatusOK {
		t.Fatalf("apply %s %d %s", name, code, raw)
	}
}

func gitApplyBody(t *testing.T, url, ref, production string, files []api.DefinitionFile) string {
	t.Helper()
	body := map[string]any{
		"files": files,
		"source": map[string]string{
			"kind":          "git",
			"url":           url,
			"ref":           ref,
			"productionRef": production,
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func appliedDigest(t *testing.T, env *env, name string) string {
	t.Helper()
	snap, err := env.srv.store.ReadAppliedSnapshot(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return snap.Digest
}

func waitDigest(t *testing.T, env *env, name, previous string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if got := appliedDigest(t, env, name); got != previous && got != "" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s digest stayed %s", name, previous)
}

func waitForClone(t *testing.T, cloner *urlCloner, url string) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		for _, got := range cloner.urls() {
			if got == url {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("clone of %s was not requested; calls %v", url, cloner.urls())
}

type urlCloner struct {
	mu    sync.Mutex
	trees map[string]urlTree
	calls []string
}

type urlTree struct {
	sha   string
	files []api.DefinitionFile
}

func newURLCloner() *urlCloner {
	return &urlCloner{trees: map[string]urlTree{}}
}

func (c *urlCloner) set(url, sha string, files []api.DefinitionFile) {
	c.mu.Lock()
	c.trees[url] = urlTree{sha: sha, files: files}
	c.mu.Unlock()
}

func (c *urlCloner) count(url string) int {
	n := 0
	for _, got := range c.urls() {
		if got == url {
			n++
		}
	}
	return n
}

func (c *urlCloner) urls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := append([]string(nil), c.calls...)
	return out
}

func (c *urlCloner) Clone(_ context.Context, url, _, dest string) (string, error) {
	c.mu.Lock()
	c.calls = append(c.calls, url)
	tree, ok := c.trees[url]
	c.mu.Unlock()
	if !ok {
		return "", errors.New("remote missing")
	}
	for _, file := range tree.files {
		if err := os.MkdirAll(dest, 0o755); err != nil {
			return "", err
		}
		if err := writeCloneFile(dest, file); err != nil {
			return "", err
		}
	}
	return tree.sha, nil
}

func writeCloneFile(dest string, file api.DefinitionFile) error {
	target := filepath.Join(dest, filepath.FromSlash(file.Path))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	return os.WriteFile(target, []byte(file.Content), 0o644)
}

package server

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/polds/factory/internal/invocation"

	"github.com/polds/factory/internal/definition"
	ghclient "github.com/polds/factory/internal/forge/github"
	"github.com/polds/factory/internal/store"
	"github.com/polds/factory/internal/webhooks"
)

func TestFactorySecretValuesDoNotCross(t *testing.T) {
	s := &Server{cfg: Config{
		Secrets: map[string]string{"TOKEN": "unprefixed"},
		FactorySecrets: map[string]map[string]string{
			"fac_a": {"TOKEN": "value-a"},
			"fac_b": {"TOKEN": "value-b"},
		},
	}}
	got, err := s.resolveFactorySecret(context.Background(), "fac_b", "TOKEN")
	if err != nil || got != "value-b" || strings.Contains(got, "value-a") || got == "unprefixed" {
		t.Fatalf("got %q err %v", got, err)
	}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_b", "OTHER"); err == nil {
		t.Fatal("missing name resolved")
	}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_c", "TOKEN"); err == nil {
		t.Fatal("unprefixed name resolved for a factory")
	}
}

func TestWebhookSecretFollowsFactory(t *testing.T) {
	s := &Server{cfg: Config{
		Secrets: map[string]string{"M5_WEBHOOK": "unprefixed"},
		FactorySecrets: map[string]map[string]string{
			"fac_a": {"M5_WEBHOOK": "value-a"},
			"fac_b": {"M5_WEBHOOK": "value-b"},
		},
	}}
	src := secretSource{s}
	got, err := src.Secret(webhooks.WithFactoryID(context.Background(), "fac_b"), "M5_WEBHOOK")
	if err != nil || got != "value-b" || got == "unprefixed" {
		t.Fatalf("got %q err %v", got, err)
	}
	if _, err := src.Secret(webhooks.WithFactoryID(context.Background(), "fac_c"), "M5_WEBHOOK"); err == nil {
		t.Fatal("other factory resolved the webhook secret")
	}
}

func TestBootstrapSecretBindsAfterCreate(t *testing.T) {
	s := &Server{cfg: Config{
		BootstrapFactory: "boot",
		BootstrapSecrets: map[string]string{"WIDGET_TOKEN": "boot-value"},
	}}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_boot", "WIDGET_TOKEN"); err == nil {
		t.Fatal("bootstrap secret resolved before create")
	}
	if err := s.bindBootstrapSecrets(context.Background(), "fac_boot", "boot", true); err != nil {
		t.Fatal(err)
	}
	got, err := s.resolveFactorySecret(context.Background(), "fac_boot", "WIDGET_TOKEN")
	if err != nil || got != "boot-value" {
		t.Fatalf("after create %q %v", got, err)
	}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_other", "WIDGET_TOKEN"); err == nil {
		t.Fatal("other factory received the bootstrap value")
	}
}

func TestPublishPlanRefusesRepoOutsideFactory(t *testing.T) {
	plan := publishPlan{
		enabled: true, repo: "other/repo", issueKey: "widget#1",
		refPrefix: defaultPublishPrefix, title: "draft", body: defaultPublishBody,
		listed: map[string]struct{}{"example/widget": {}},
	}
	err := plan.closed()
	if err == nil || !strings.Contains(err.Error(), reasonRepo) {
		t.Fatal(err)
	}
	for _, needle := range []string{"99", "https://", "factory/draft-abc", strings.Repeat("a", 40)} {
		if strings.Contains(err.Error(), needle) {
			t.Fatalf("error leaked %s: %v", needle, err)
		}
	}
	plan.repo = "example/widget"
	if err := plan.closed(); err != nil {
		t.Fatal(err)
	}
	plan.enabled = false
	if err := plan.closed(); err != nil {
		t.Fatal(err)
	}
}

func TestMintRefusesUnlistedBeforeLookup(t *testing.T) {
	app := &countApp{}
	s := &Server{cfg: Config{GitHubTokenMode: tokenModeApp}, integ: m4State{githubApp: app}}
	s.loaded = loaded{factory: store.Factory{ID: "fac_b"}, tree: &definition.Tree{Factory: definition.Factory{}}}
	for _, run := range []store.Run{
		{FactoryID: "fac_b", Repo: "other/repo"},
		{FactoryID: "", Repo: "other/repo"},
		{FactoryID: "fac_missing", Repo: "other/repo"},
	} {
		app.lookups = 0
		_, err := s.mintGitHubToken(context.Background(), run, boundAgent{})
		if err == nil || app.lookups != 0 {
			t.Fatalf("run %+v err %v lookups %d", run.FactoryID, err, app.lookups)
		}
	}
}

func TestEmptyGrantMapDoesNotResolveSharedSecret(t *testing.T) {
	s := &Server{cfg: Config{Secrets: map[string]string{"GH_TOKEN": "shared"}}}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_a", "GH_TOKEN"); err == nil {
		t.Fatal("empty grant map resolved a shared secret")
	}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_b", "GH_TOKEN"); err == nil {
		t.Fatal("second factory resolved the shared secret")
	}
}

func TestBootstrapDoesNotCrossFactories(t *testing.T) {
	s := &Server{cfg: Config{
		BootstrapFactory: "boot",
		BootstrapSecrets: map[string]string{"WIDGET_TOKEN": "boot-value"},
	}}
	if err := s.bindBootstrapSecrets(context.Background(), "fac_boot", "boot", true); err != nil {
		t.Fatal(err)
	}
	if err := s.bindBootstrapSecrets(context.Background(), "fac_other", "other", true); err != nil {
		t.Fatal(err)
	}
	got, err := s.resolveFactorySecret(context.Background(), "fac_boot", "WIDGET_TOKEN")
	if err != nil || got != "boot-value" {
		t.Fatalf("bootstrap %q %v", got, err)
	}
	if _, err := s.resolveFactorySecret(context.Background(), "fac_other", "WIDGET_TOKEN"); err == nil {
		t.Fatal("second factory received the bootstrap grant")
	}
}

func TestFrozenWUnchangedAfterOpen(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Fatal("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	item, err := env.srv.store.CreateWorkItem(ctx, store.NewWorkItem{
		FactoryID: fac.ID, Source: store.SourceManual, Title: "frozen w", Stage: store.StagePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := env.srv.store.InsertInvocation(ctx, store.InsertInvocationParams{
		FactoryID: fac.ID, ProfileName: "scan", SourceOccurrenceKey: "frozen-w",
		CanonicalDigest: "digest-w", DefinitionDigest: "def", State: invocation.StateAccepted,
		Intent: "new", Priority: "interactive", WorkItemID: item.ID,
		PrincipalJSON: json.RawMessage(`{"kind":"api-key","actor":"api-key"}`),
	})
	if err != nil || !row.Created {
		t.Fatalf("invocation %+v %v", row, err)
	}
	frozen := `{"prompt_byte_cap":8,"max_tokens":8,"models":[{"name":"frozen","input_cost_per_token":"0.000001","output_cost_per_token":"0.000001"}]}`
	if err := env.srv.store.PutFrozenRun(ctx, row.Row.ID, store.FrozenRun{RatesJSON: json.RawMessage(frozen)}); err != nil {
		t.Fatal(err)
	}
	want, ok := priceW(frozen)
	if !ok {
		t.Fatal("frozen document has no W")
	}
	env.srv.cfg.SpendPrice = `{"prompt_byte_cap":8,"max_tokens":8,"models":[{"name":"live","input_cost_per_token":"1","output_cost_per_token":"1"}]}`
	t.Setenv("FACTORY_SPEND_PRICE", env.srv.cfg.SpendPrice)
	got, priced := env.srv.invocationW(ctx, row.Row.ID)
	live, _ := priceW(env.srv.cfg.SpendPrice)
	if !priced || got != want || got == live {
		t.Fatalf("W %d priced %v frozen %d live %d", got, priced, want, live)
	}
}

func TestFrozenPriceDoesNotReadProcessEnv(t *testing.T) {
	price := `{"prompt_byte_cap":8,"max_tokens":8,"models":[{"name":"live","input_cost_per_token":"1","output_cost_per_token":"1"}]}`
	s := &Server{cfg: Config{SpendPrice: price}}
	t.Setenv("FACTORY_SPEND_PRICE", price)
	if _, priced := s.invocationW(context.Background(), ""); priced {
		t.Fatal("missing frozen document was priced from the process env")
	}
	if _, priced := s.invocationW(context.Background(), "inv_missing"); priced {
		t.Fatal("unreadable frozen document was priced from the process env")
	}
}

func TestBindBootstrapDoesNotRaceResolve(t *testing.T) {
	s := &Server{cfg: Config{
		BootstrapFactory: "boot",
		BootstrapSecrets: map[string]string{"WIDGET_TOKEN": "boot-value"},
	}}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if err := s.bindBootstrapSecrets(context.Background(), "fac_boot", "boot", true); err != nil {
				t.Errorf("bind %v", err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_, _ = s.resolveFactorySecret(context.Background(), "fac_boot", "WIDGET_TOKEN")
		}
	}()
	wg.Wait()
}

func TestMintRefusesRepoBeforeInstallationLookup(t *testing.T) {
	app := &countApp{}
	s := &Server{
		cfg:   Config{GitHubTokenMode: tokenModeApp},
		integ: m4State{githubApp: app},
		loaded: loaded{
			factory: store.Factory{ID: "fac_b"},
			tree: &definition.Tree{Factory: definition.Factory{Repositories: []definition.Repository{
				{Owner: "example", Name: "widget"},
			}}},
		},
	}
	_, err := s.mintGitHubToken(context.Background(), store.Run{FactoryID: "fac_b", Repo: "other/repo"}, boundAgent{})
	if err == nil || app.lookups != 0 {
		t.Fatalf("err %v lookups %d", err, app.lookups)
	}
}

func TestRoleFilesMintUsesStoredPolicy(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Fatal("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writePipeline(t, 1)
	}})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "pipe")
	if err != nil {
		t.Fatal(err)
	}
	item, err := env.srv.store.CreateWorkItem(ctx, store.NewWorkItem{
		FactoryID: fac.ID, Source: store.SourceManual, Title: "role files", Stage: store.StagePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := env.srv.store.InsertInvocation(ctx, store.InsertInvocationParams{
		FactoryID: fac.ID, ProfileName: "scan", SourceOccurrenceKey: "role-files-mint",
		CanonicalDigest: "digest-role", DefinitionDigest: "def", State: invocation.StateAccepted,
		Intent: "new", Priority: "interactive", WorkItemID: item.ID, NeutralStage: true,
		PrincipalJSON: json.RawMessage(`{"kind":"api-key","actor":"api-key"}`),
	})
	if err != nil || !row.Created {
		t.Fatalf("invocation %+v %v", row, err)
	}
	agents, err := env.srv.store.ListAgents(ctx, fac.ID)
	if err != nil || len(agents) == 0 {
		t.Fatal(err)
	}
	if _, _, err := env.srv.store.OpenNativeTree(ctx, store.OpenTreeInput{
		FactoryID: fac.ID, InvocationID: row.Row.ID, AgentID: agents[0].ID,
		WorkItemID: item.ID, Stage: store.StagePlanning, Tree: bundledProof(),
		CeilingCents: 2500, Slots: 2, MaxLive: 4,
	}); err != nil {
		t.Fatal(err)
	}
	stored, err := env.srv.store.GetNativePolicy(ctx, row.Row.ID)
	if err != nil || stored.BundleMode != definition.BundleModeRoleFiles {
		t.Fatalf("policy mode %q %v", stored.BundleMode, err)
	}
	env.srv.loaded.tree.Factory.Repositories = []definition.Repository{{Owner: "example", Name: "widget"}}
	app := &countApp{install: 7}
	env.srv.integ.githubApp = app
	env.srv.cfg.GitHubTokenMode = tokenModeApp
	run := store.Run{FactoryID: fac.ID, Repo: "example/widget", WorkItemID: item.ID}
	_, err = env.srv.mintGitHubToken(ctx, run, boundAgent{})
	if app.lookups != 1 || app.perms["contents"] != "read" || app.perms["metadata"] != "read" || app.perms["pull_requests"] != "" {
		t.Fatalf("stored policy lookups %d perms %+v err %v", app.lookups, app.perms, err)
	}
	if _, err := env.raw.Exec(ctx, "DROP TABLE native_policies"); err != nil {
		t.Fatal(err)
	}
	if _, perr := env.srv.mintPerms(ctx, run, ghclient.DefaultPermissions); perr == nil {
		t.Fatal("policy read error returned permissions")
	}
	app.lookups = 0
	_, err = env.srv.mintGitHubToken(ctx, run, boundAgent{})
	if app.lookups != 0 {
		t.Fatalf("policy read error lookups %d err %v", app.lookups, err)
	}
}

func TestStoreNameOmitsRetiredPrefix(t *testing.T) {
	body, err := os.ReadFile("disposable.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	start := strings.Index(text, "func storeName")
	end := strings.Index(text[start:], "\nfunc ")
	chunk := text[start : start+end]
	create := strings.Index(text, "func newDisposableName")
	createEnd := strings.Index(text[create:], "\nfunc ")
	chunk += text[create : create+createEnd]
	if strings.Contains(strings.ToLower(chunk), string([]byte{100, 114, 101, 97, 109, 100})) {
		t.Fatal("create path names the retired prefix")
	}
	name, err := newDisposableName()
	if err != nil || !storeName(name) || !strings.HasPrefix(name, "factory_ev_") {
		t.Fatalf("name %s %v", name, err)
	}
}

type countApp struct {
	lookups int
	perms   map[string]string
	install int64
}

func (c *countApp) InstallationByRepo(context.Context, string) (int64, error) {
	c.lookups++
	if c.install == 0 {
		return 0, errors.New("installation lookup")
	}
	return c.install, nil
}

func (c *countApp) InstallationToken(_ context.Context, _ int64, _ []string, perms map[string]string) (ghclient.Token, error) {
	c.perms = perms
	return ghclient.Token{}, nil
}

func (c *countApp) CreateCheckRun(context.Context, ghclient.Token, string, string, ghclient.CheckRun) (int64, error) {
	return 0, nil
}

func (c *countApp) UpdateCheckRun(context.Context, ghclient.Token, string, int64, ghclient.CheckRun) error {
	return nil
}

func (c *countApp) UpsertIssueComment(context.Context, ghclient.Token, string, int, string, string) error {
	return nil
}

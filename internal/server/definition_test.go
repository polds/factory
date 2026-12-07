package server

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"testing"

	"github.com/polds/factory/internal/definition"
)

func TestAPIStagingBootstrapResolvesToken(t *testing.T) {
	env := bootBootstrap(t)
	ctx := context.Background()
	id := publishNamed(t, env, "boot")
	got, err := env.srv.resolveFactorySecret(ctx, id, "GH_TOKEN")
	if err != nil || got != bootstrapToken {
		t.Fatalf("staging create err %v", err)
	}
}

func TestSecondFactoryDoesNotReceiveBootstrap(t *testing.T) {
	env := bootBootstrap(t)
	ctx := context.Background()
	bootID := publishNamed(t, env, "boot")
	otherID := publishNamed(t, env, "other")
	if _, err := env.srv.resolveFactorySecret(ctx, otherID, "GH_TOKEN"); err == nil {
		t.Fatal("second factory resolved the bootstrap secret")
	}
	env.srv.mu.Lock()
	if env.srv.cfg.FactorySecrets == nil {
		env.srv.cfg.FactorySecrets = map[string]map[string]string{}
	}
	env.srv.cfg.FactorySecrets[otherID] = map[string]string{"GH_TOKEN": "b-token"}
	env.srv.mu.Unlock()
	got, err := env.srv.resolveFactorySecret(ctx, bootID, "GH_TOKEN")
	if err != nil || got != bootstrapToken {
		t.Fatalf("bootstrap factory err %v", err)
	}
	got, err = env.srv.resolveFactorySecret(ctx, otherID, "GH_TOKEN")
	if err != nil || got != "b-token" {
		t.Fatalf("factory B err %v", err)
	}
}

func TestRenamedFactoryDoesNotReceiveBootstrap(t *testing.T) {
	env := bootBootstrap(t)
	ctx := context.Background()
	holder := publishNamed(t, env, "boot")
	other := publishNamed(t, env, "other")
	if _, err := env.raw.Exec(ctx, `UPDATE factories SET name = 'boot-retired' WHERE id = $1`, holder); err != nil {
		t.Fatal(err)
	}
	if _, err := env.raw.Exec(ctx, `UPDATE factories SET name = 'boot' WHERE id = $1`, other); err != nil {
		t.Fatal(err)
	}
	again := publishNamed(t, env, "boot")
	if again != other {
		t.Fatalf("rename apply id %s want %s", again, other)
	}
	if _, err := env.srv.resolveFactorySecret(ctx, other, "GH_TOKEN"); err == nil {
		t.Fatal("renamed factory resolved the bootstrap secret")
	}
	got, err := env.srv.resolveFactorySecret(ctx, holder, "GH_TOKEN")
	if err != nil || got != bootstrapToken {
		t.Fatalf("original factory err %v", err)
	}
}

func TestRestartKeepsGrantOnOriginalFactory(t *testing.T) {
	e := boot(t, bootOpts{configure: appMode(t)})
	ctx := context.Background()
	a, err := e.srv.store.GetFactory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	want := e.srv.cfg.BootstrapSecrets["GH_TOKEN"]
	b := publishNamed(t, e, "other")
	if _, err := e.raw.Exec(ctx, `UPDATE factories SET name = 'm2-retired' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.raw.Exec(ctx, `UPDATE factories SET name = 'm2' WHERE id = $1`, b); err != nil {
		t.Fatal(err)
	}
	restartFromEnv(t, e)
	if ghToken(t, e, b) == want {
		t.Fatalf("factory %s resolved the bootstrap grant after restart", b)
	}
	if ghToken(t, e, a.ID) != want {
		t.Fatal("original factory lost the bootstrap grant after restart")
	}
}

func TestRestartDoesNotGrantANewFactory(t *testing.T) {
	e := boot(t, bootOpts{configure: appMode(t)})
	ctx := context.Background()
	a, err := e.srv.store.GetFactory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	want := e.srv.cfg.BootstrapSecrets["GH_TOKEN"]
	if _, err := e.raw.Exec(ctx, `UPDATE factories SET name = 'm2-retired' WHERE id = $1`, a.ID); err != nil {
		t.Fatal(err)
	}
	restartFromEnv(t, e)
	c, err := e.srv.store.GetFactory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == a.ID {
		t.Fatal("restart reused the renamed factory")
	}
	if ghToken(t, e, c.ID) == want {
		t.Fatalf("new factory %s resolved the bootstrap grant", c.ID)
	}
	if ghToken(t, e, a.ID) != want {
		t.Fatal("original factory lost the bootstrap grant after restart")
	}
}

func TestStagingRestartKeepsGrant(t *testing.T) {
	mode := appMode(t)
	e := boot(t, bootOpts{configure: func(cfg *Config) {
		mode(cfg)
		cfg.BootstrapFactory = "boot"
		cfg.BootstrapSecrets = map[string]string{"GH_TOKEN": bootstrapToken}
	}})
	ctx := context.Background()
	a := publishNamed(t, e, "boot")
	restartFromEnv(t, e)
	again := publishNamed(t, e, "boot")
	if again != a || ghToken(t, e, a) != bootstrapToken {
		t.Fatalf("after restart id %s grant %s", again, ghToken(t, e, a))
	}
	if _, err := e.raw.Exec(ctx, `UPDATE factories SET name = 'boot-retired' WHERE id = $1`, a); err != nil {
		t.Fatal(err)
	}
	b := publishNamed(t, e, "boot")
	if ghToken(t, e, b) == bootstrapToken || ghToken(t, e, a) != bootstrapToken {
		t.Fatalf("renamed-away create leaked or dropped the grant")
	}
}

func TestDeletedFactoryDoesNotReclaimGrant(t *testing.T) {
	e := boot(t, bootOpts{configure: appMode(t)})
	ctx := context.Background()
	a, err := e.srv.store.GetFactory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	want := e.srv.cfg.BootstrapSecrets["GH_TOKEN"]
	if ghToken(t, e, a.ID) != want {
		t.Fatal("create did not bind the bootstrap grant")
	}
	for _, stmt := range []string{
		`UPDATE factories SET current_definition_id = NULL WHERE id = $1`,
		`DELETE FROM agents WHERE factory_id = $1`,
		`DELETE FROM runners WHERE factory_id = $1`,
		`DELETE FROM definitions WHERE factory_id = $1`,
		`DELETE FROM factory_api_keys WHERE factory_id = $1`,
		`DELETE FROM factory_budgets WHERE factory_id = $1`,
		`DELETE FROM factories WHERE id = $1`,
	} {
		if _, err := e.raw.Exec(ctx, stmt, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	restartFromEnv(t, e)
	c, err := e.srv.store.GetFactory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == a.ID {
		t.Fatal("restart reused the deleted factory")
	}
	if ghToken(t, e, c.ID) == want {
		t.Fatalf("new factory %s resolved the bootstrap grant after the stored row was deleted", c.ID)
	}
}

func TestPathBootstrapStillBinds(t *testing.T) {
	env := boot(t, bootOpts{})
	ctx := context.Background()
	fac, err := env.srv.store.GetFactory(ctx, "m2")
	if err != nil {
		t.Fatal(err)
	}
	got, err := env.srv.resolveFactorySecret(ctx, fac.ID, "GH_TOKEN")
	want := env.srv.cfg.BootstrapSecrets["GH_TOKEN"]
	if err != nil || got != want || want == "" {
		t.Fatalf("path bootstrap err %v", err)
	}
	if _, err := env.srv.store.GetFactory(ctx, "m2"); err != nil {
		t.Fatal(err)
	}
}

const bootstrapToken = "staged-token"

func appMode(t *testing.T) func(*Config) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return func(cfg *Config) {
		cfg.GitHubTokenMode = "app"
		cfg.GitHubAppID = 1
		cfg.GitHubAppKey = key
	}
}

func restartFromEnv(t *testing.T, e *env) {
	t.Helper()
	e.stop(t)
	e.srv.cfg.FactorySecrets = nil
	e.srv.bootstrapFactoryID = ""
	e.start(t)
}

func ghToken(t *testing.T, e *env, id string) string {
	t.Helper()
	value, err := e.srv.resolveFactorySecret(context.Background(), id, "GH_TOKEN")
	if err != nil {
		return ""
	}
	return value
}

func bootBootstrap(t *testing.T) *env {
	t.Helper()
	env := boot(t, bootOpts{configure: func(cfg *Config) {
		cfg.BootstrapFactory = "boot"
		cfg.BootstrapSecrets = map[string]string{"GH_TOKEN": bootstrapToken}
	}})
	env.srv.cfg.GitHubTokenMode = "app"
	return env
}

func publishNamed(t *testing.T, env *env, name string) string {
	t.Helper()
	dir := t.TempDir()
	if err := writeNamedFactory(dir, name, false); err != nil {
		t.Fatal(err)
	}
	if err := env.srv.publishDirectory(context.Background(), dir); err != nil {
		t.Fatal(err)
	}
	fac, err := env.srv.store.GetFactory(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	if fac.ID == "" {
		t.Fatal("factory id empty")
	}
	return fac.ID
}

func TestApplyDefaultRatesRejectsZeroDocument(t *testing.T) {
	zero := `{"prompt_byte_cap":400000,"max_tokens":8192,"models":[{"name":"m","input_cost_per_token":"0","output_cost_per_token":"0"}]}`
	srv := &Server{cfg: Config{DefaultRates: zero}}
	tree := &definition.Tree{}
	if err := srv.applyDefaultRates(tree); err == nil {
		t.Fatal("zero chart default applied")
	}
	if tree.Factory.Inference != nil && tree.Factory.Inference.Rates != nil {
		t.Fatal("zero rates were copied")
	}
	sibling := `{"prompt_byte_cap":400000,"max_tokens":8192,"models":[{"name":"m","input_cost_per_token":"0.0","output_cost_per_token":"0.000"},{"name":"f","input_cost_per_token":"0.000003","output_cost_per_token":"0.000015"}]}`
	srv.cfg.DefaultRates = sibling
	if err := srv.applyDefaultRates(tree); err == nil {
		t.Fatal("zero sibling chart default applied")
	}
	priced := `{"prompt_byte_cap":400000,"max_tokens":8192,"models":[{"name":"priced","input_cost_per_token":"0.000003","output_cost_per_token":"0.000015"}]}`
	srv.cfg.DefaultRates = priced
	if err := srv.applyDefaultRates(tree); err != nil {
		t.Fatal(err)
	}
	if tree.Factory.Inference == nil || tree.Factory.Inference.Rates == nil || len(tree.Factory.Inference.Rates.Models) != 1 || tree.Factory.Inference.Rates.Models[0].Name != "priced" {
		t.Fatalf("rates %+v", tree.Factory.Inference)
	}
}

package server

import (
	"context"
	"testing"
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

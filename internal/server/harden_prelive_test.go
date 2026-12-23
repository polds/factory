package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/store"
)

func TestBootFillsRoleCacheWithoutManualSeed(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	rootDir, _, pins := loadBundle(t)
	commitRoleSource(t, rootDir)
	commit := strings.TrimSpace(gitServer(t, rootDir, "rev-parse", "HEAD"))
	env := boot(t, bootOpts{
		definition: func(t *testing.T) string {
			dir := writeBundleDefinition(t, "")
			writeRolePins(t, dir, commit)
			return dir
		},
		configure: func(cfg *Config) {
			cfg.RoleGitCloner = localRoleCloner{dir: rootDir}
		},
	})
	ctx := context.Background()
	fac, agentID, itemID, invocationID := nativeLeaseFixture(t, env, "pipe", "native:harden:role-cache", store.StagePlanning)
	prepareBundleGoal(t, env, fac.ID, invocationID, itemID)
	tree := loadBundleTree(t, rootDir, pins)
	tree.SourceCommit = commit
	if got := roleCacheDir(fac.ID, commit); got == "" {
		t.Fatal("startup left the role cache empty")
	}
	opened, err := env.srv.OpenNativeTree(ctx, "pipe", invocationID, apiTree(tree, agentID, itemID))
	if err != nil || opened.RootTaskID == "" {
		t.Fatalf("open without PutRoleCache: %v", err)
	}
	layout := env.srv.roleLayout()
	if err := definition.AttestRoleSource(ctx, roleCacheDir(fac.ID, commit), commit, tree, layout); err != nil {
		t.Fatal(err)
	}
}

func TestDefinitionReloadRefillsRoleCache(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	rootDir, _, pins := loadBundle(t)
	commitRoleSource(t, rootDir)
	commit := strings.TrimSpace(gitServer(t, rootDir, "rev-parse", "HEAD"))
	env := boot(t, bootOpts{
		definition: func(t *testing.T) string {
			dir := writeBundleDefinition(t, "")
			writeRolePins(t, dir, commit)
			return dir
		},
		configure: func(cfg *Config) {
			cfg.RoleGitCloner = localRoleCloner{dir: rootDir}
		},
	})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "pipe")
	if err != nil {
		t.Fatal(err)
	}
	roleCacheMu.Lock()
	delete(roleCache, fac.ID+"\x00"+strings.ToLower(commit))
	roleCacheMu.Unlock()
	if _, _, err := env.srv.ApplyDefinition(ctx, "pipe"); err != nil {
		t.Fatal(err)
	}
	if got := roleCacheDir(fac.ID, commit); got == "" {
		t.Fatal("definition reload left the role cache empty")
	}
	_, agentID, itemID, invocationID := nativeLeaseFixture(t, env, "pipe", "native:harden:role-reload", store.StagePlanning)
	prepareBundleGoal(t, env, fac.ID, invocationID, itemID)
	tree := loadBundleTree(t, rootDir, pins)
	tree.SourceCommit = commit
	opened, err := env.srv.OpenNativeTree(ctx, "pipe", invocationID, apiTree(tree, agentID, itemID))
	if err != nil || opened.RootTaskID == "" {
		t.Fatalf("open after reload: %v", err)
	}
}

func TestCeilingExceedsFactoryCapReturns422(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writeBundleDefinition(t, "")
	}})
	_, _, _, invocationID := nativeLeaseFixture(t, env, "pipe", "native:harden:ceiling", store.StagePlanning)
	body := `{
		"personas":[
			{"name":"coordinator","role":"manager"},
			{"name":"lead","reportsTo":"coordinator","spawnableBy":["coordinator"],"role":"manager"},
			{"name":"specialist-a","reportsTo":"lead","spawnableBy":["lead"],"role":"specialist"},
			{"name":"specialist-b","reportsTo":"lead","spawnableBy":["lead"],"role":"specialist"}
		],
		"maxDepth":2,"absoluteMaxDepth":8,"delegation":"direct_manager",
		"synthetic":true,"nativeHierarchy":true,"ceilingCents":2501,"slots":1,"maxLive":4
	}`
	status, raw := env.authed(t, http.MethodPost, "/api/v1/factory/pipe/invocations/"+invocationID+"/native-tree", body)
	if status != http.StatusUnprocessableEntity {
		t.Fatalf("status %d body %s", status, raw)
	}
	var problem api.Problem
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatal(err)
	}
	if problem.Status != http.StatusUnprocessableEntity || problem.Detail != "ceiling exceeds factory cap" {
		t.Fatalf("problem %+v", problem)
	}
	if countQuery(t, env, `SELECT count(*) FROM native_policies WHERE invocation_id = $1`, invocationID) != 0 {
		t.Fatal("over-cap open wrote a policy")
	}
}

func TestReserveRejectsForeignScopeIDs(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writeBundleDefinition(t, "")
	}})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "pipe")
	if err != nil {
		t.Fatal(err)
	}
	owner := nativeInvocation(t, env, fac.ID, "", "native:harden:scope-owner")
	caller := nativeInvocation(t, env, fac.ID, "", "native:harden:scope-caller")
	ownerScope := "invocation:" + owner
	if _, err := env.srv.ReserveNative(ctx, "pipe", owner, api.NativeReserveRequest{
		IdempotencyKey: "owner-hold", Cents: 10, ScopeIDs: []string{ownerScope}, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	before := scopeReserved(t, env, ownerScope)
	_, err = env.srv.ReserveNative(ctx, "pipe", caller, api.NativeReserveRequest{
		IdempotencyKey: "foreign-hold", Cents: 10, ScopeIDs: []string{ownerScope}, CeilingCents: 2500,
	})
	if err == nil {
		t.Fatal("foreign scopeIds accepted")
	}
	if scopeReserved(t, env, ownerScope) != before {
		t.Fatal("foreign scope row was mutated")
	}
	status, raw := env.authed(t, http.MethodPost, "/api/v1/factory/pipe/invocations/"+caller+"/budget/reserve",
		`{"idempotencyKey":"foreign-http","cents":10,"ceilingCents":2500,"scopeIds":["`+ownerScope+`"]}`)
	if status != http.StatusForbidden {
		t.Fatalf("foreign reserve status %d body %s", status, raw)
	}
	if scopeReserved(t, env, ownerScope) != before {
		t.Fatal("foreign HTTP reserve mutated the owner scope")
	}
	ok, err := env.srv.ReserveNative(ctx, "pipe", caller, api.NativeReserveRequest{
		IdempotencyKey: "own-hold", Cents: 10, ScopeIDs: []string{"invocation:" + caller}, CeilingCents: 2500,
	})
	if err != nil || ok.ID == "" {
		t.Fatalf("owned reserve %+v %v", ok, err)
	}
}

func TestReserveReplayRejectsForeignScopeIDs(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writeBundleDefinition(t, "")
	}})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "pipe")
	if err != nil {
		t.Fatal(err)
	}
	owner := nativeInvocation(t, env, fac.ID, "", "native:harden:replay-owner")
	caller := nativeInvocation(t, env, fac.ID, "", "native:harden:replay-caller")
	if _, err := env.srv.ReserveNative(ctx, "pipe", caller, api.NativeReserveRequest{
		IdempotencyKey: "replay-key", Cents: 10, ScopeIDs: []string{"invocation:" + caller}, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	ownerScope := "invocation:" + owner
	if _, err := env.srv.ReserveNative(ctx, "pipe", owner, api.NativeReserveRequest{
		IdempotencyKey: "owner-hold", Cents: 10, ScopeIDs: []string{ownerScope}, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	before := scopeReserved(t, env, ownerScope)
	_, err = env.srv.ReserveNative(ctx, "pipe", caller, api.NativeReserveRequest{
		IdempotencyKey: "replay-key", Cents: 10, ScopeIDs: []string{ownerScope}, CeilingCents: 2500,
	})
	if err == nil {
		t.Fatal("replay with foreign scopeIds accepted")
	}
	if scopeReserved(t, env, ownerScope) != before {
		t.Fatal("replay mutated the foreign scope")
	}
	status, raw := env.authed(t, http.MethodPost, "/api/v1/factory/pipe/invocations/"+caller+"/budget/reserve",
		`{"idempotencyKey":"replay-key","cents":10,"ceilingCents":2500,"scopeIds":["`+ownerScope+`"]}`)
	if status != http.StatusForbidden {
		t.Fatalf("replay foreign reserve status %d body %s", status, raw)
	}
	if scopeReserved(t, env, ownerScope) != before {
		t.Fatal("replay HTTP mutated the foreign scope")
	}
}

func TestReserveRejectsCrossFactoryScopeIDs(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writeBundleDefinition(t, "")
	}})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "pipe")
	if err != nil {
		t.Fatal(err)
	}
	caller := nativeInvocation(t, env, fac.ID, "", "native:harden:cross-caller")
	if _, err := env.raw.Exec(ctx, `
		INSERT INTO factories (id, name, alias, schema_version, definition_source)
		SELECT $1, $2, '', schema_version, definition_source FROM factories WHERE id = $3`,
		"fac_harden_other", "harden-other", fac.ID); err != nil {
		t.Fatal(err)
	}
	otherInv := nativeInvocation(t, env, "fac_harden_other", "", "native:harden:cross-other")
	otherScope := "factory:fac_harden_other:" + otherInv
	if _, err := env.srv.ReserveNative(ctx, "harden-other", otherInv, api.NativeReserveRequest{
		IdempotencyKey: "other-hold", Cents: 12, ScopeIDs: []string{otherScope}, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	before := scopeReserved(t, env, otherScope)
	status, raw := env.authed(t, http.MethodPost, "/api/v1/factory/pipe/invocations/"+caller+"/budget/reserve",
		`{"idempotencyKey":"cross-http","cents":10,"ceilingCents":2500,"scopeIds":["`+otherScope+`"]}`)
	if status != http.StatusForbidden {
		t.Fatalf("cross-factory reserve status %d body %s", status, raw)
	}
	if scopeReserved(t, env, otherScope) != before {
		t.Fatal("cross-factory HTTP reserve mutated the foreign scope")
	}
}

func TestAttestMissLazyFillsRoleCache(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	rootDir, _, pins := loadBundle(t)
	commitRoleSource(t, rootDir)
	commit := strings.TrimSpace(gitServer(t, rootDir, "rev-parse", "HEAD"))
	env := boot(t, bootOpts{
		definition: func(t *testing.T) string {
			return writeBundleDefinition(t, "")
		},
		configure: func(cfg *Config) {
			cfg.RoleGitCloner = localRoleCloner{dir: rootDir}
		},
	})
	ctx := context.Background()
	fac, agentID, itemID, invocationID := nativeLeaseFixture(t, env, "pipe", "native:harden:lazy-fill", store.StagePlanning)
	prepareBundleGoal(t, env, fac.ID, invocationID, itemID)
	roleCacheMu.Lock()
	delete(roleCache, fac.ID+"\x00"+strings.ToLower(commit))
	roleCacheMu.Unlock()
	if got := roleCacheDir(fac.ID, commit); got != "" {
		t.Fatal("cache was not empty before attest")
	}
	tree := loadBundleTree(t, rootDir, pins)
	tree.SourceCommit = commit
	opened, err := env.srv.OpenNativeTree(ctx, "pipe", invocationID, apiTree(tree, agentID, itemID))
	if err != nil || opened.RootTaskID == "" {
		t.Fatalf("lazy fill open: %v", err)
	}
	if got := roleCacheDir(fac.ID, commit); got == "" {
		t.Fatal("attest miss did not populate the role cache")
	}
}

func TestCloneRoleGitFetchesLocalCommit(t *testing.T) {
	src := t.TempDir()
	gitServer(t, src, "init")
	gitServer(t, src, "config", "user.email", "t@example.com")
	gitServer(t, src, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(src, "ROLE.md"), []byte("seat\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitServer(t, src, "add", "ROLE.md")
	gitServer(t, src, "commit", "-m", "roles")
	commit := strings.TrimSpace(gitServer(t, src, "rev-parse", "HEAD"))
	bare := t.TempDir()
	gitServer(t, src, "clone", "--bare", src, bare)
	dest := t.TempDir()
	sha, err := cloneRoleGit(context.Background(), bare, commit, dest, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(sha, commit) {
		t.Fatalf("cloned %s want %s", sha, commit)
	}
	body, err := os.ReadFile(filepath.Join(dest, "ROLE.md"))
	if err != nil || string(body) != "seat\n" {
		t.Fatalf("checkout %q %v", body, err)
	}
}

func writeRolePins(t *testing.T, dir, commit string) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"commit": commit})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "role-pins.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func scopeReserved(t *testing.T, env *env, scopeID string) int64 {
	t.Helper()
	var n int64
	if err := env.raw.QueryRow(context.Background(), `SELECT reserved_cents FROM budget_scopes WHERE scope_id = $1`, scopeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// localRoleCloner copies one prepared checkout. Production clones the factory role repo.
type localRoleCloner struct {
	dir string
}

func (c localRoleCloner) Clone(ctx context.Context, url, ref, dest string) (string, error) {
	return (gitCloner{}).Clone(ctx, c.dir, ref, dest)
}

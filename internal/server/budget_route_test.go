package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/invocation"
	"github.com/polds/factory/internal/store"
)

type factoryBudget struct {
	CeilingCents  int64 `json:"ceilingCents"`
	SpentCents    int64 `json:"spentCents"`
	ReservedCents int64 `json:"reservedCents"`
}

func TestFactoryBudgetRouteReadsAndIsolatesSpend(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{
		definition: func(t *testing.T) string { return t.TempDir() },
		configure: func(cfg *Config) {
			cfg.DefinitionSource = "api"
			appMode(t)(cfg)
		},
	})
	pushBudgetFactory(t, env, "alpha", 1800)
	pushBudgetFactory(t, env, "beta", 900)

	ctx := context.Background()
	alpha, err := env.srv.factory(ctx, "alpha")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := env.srv.factory(ctx, "beta")
	if err != nil {
		t.Fatal(err)
	}
	if err := env.srv.store.PutFactoryKey(ctx, alpha.ID, "alpha-key"); err != nil {
		t.Fatal(err)
	}
	if err := env.srv.store.PutFactoryKey(ctx, beta.ID, "beta-key"); err != nil {
		t.Fatal(err)
	}

	adminA := getBudget(t, env, env.apiKey, "alpha", http.StatusOK)
	adminB := getBudget(t, env, env.apiKey, "beta", http.StatusOK)
	if adminA.CeilingCents != 1800 || adminA.SpentCents != 0 || adminA.ReservedCents != 0 {
		t.Fatalf("admin alpha %+v", adminA)
	}
	if adminB.CeilingCents != 900 || adminB.SpentCents != 0 || adminB.ReservedCents != 0 {
		t.Fatalf("admin beta %+v", adminB)
	}

	scopedA := getBudget(t, env, "alpha-key", "alpha", http.StatusOK)
	if scopedA != adminA {
		t.Fatalf("scoped alpha %+v want %+v", scopedA, adminA)
	}

	status, body := budgetDo(t, env, "alpha-key", http.MethodGet, "/api/v1/factory/beta/budget")
	if status != http.StatusNotFound || len(bytes.TrimSpace(body)) != 0 {
		t.Fatalf("cross-factory status %d body %q", status, body)
	}

	status, body = budgetDo(t, env, "", http.MethodGet, "/api/v1/factory/alpha/budget")
	if status != http.StatusUnauthorized {
		t.Fatalf("no key status %d body %s", status, body)
	}

	status, body = budgetDo(t, env, env.apiKey, http.MethodGet, "/api/v1/factory/missing/budget")
	if status != http.StatusNotFound {
		t.Fatalf("unknown factory status %d body %s", status, body)
	}

	item, err := env.srv.store.CreateWorkItem(ctx, store.NewWorkItem{
		FactoryID: alpha.ID, Source: store.SourceManual, Title: "budget", Stage: store.StagePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	inv, err := env.srv.store.InsertInvocation(ctx, store.InsertInvocationParams{
		FactoryID: alpha.ID, ProfileName: "scan", SourceOccurrenceKey: "budget-route",
		CanonicalDigest: "digest-budget", DefinitionDigest: "def", State: invocation.StateAccepted,
		Intent: "new", Priority: "interactive", WorkItemID: item.ID,
		PrincipalJSON: json.RawMessage(`{"kind":"api-key","actor":"api-key"}`),
	})
	if err != nil || !inv.Created {
		t.Fatalf("invocation %+v %v", inv, err)
	}
	reserveBody := fmt.Sprintf(`{"idempotencyKey":"budget-hold","cents":15,"ceilingCents":900,"scopeIds":[%q]}`, "invocation:"+inv.Row.ID)
	status, raw := env.authed(t, http.MethodPost, "/api/v1/factory/"+alpha.ID+"/invocations/"+inv.Row.ID+"/budget/reserve", reserveBody)
	if status != http.StatusOK {
		t.Fatalf("reserve %d %s", status, raw)
	}
	var reserved api.NativeReservation
	if err := json.Unmarshal(raw, &reserved); err != nil || reserved.ID == "" {
		t.Fatalf("reserve body %s err %v", raw, err)
	}

	afterA := getBudget(t, env, env.apiKey, "alpha", http.StatusOK)
	afterB := getBudget(t, env, env.apiKey, "beta", http.StatusOK)
	if afterA.ReservedCents != 15 || afterA.SpentCents != 0 || afterA.CeilingCents != 1800 {
		t.Fatalf("alpha after reserve %+v", afterA)
	}
	if afterB != adminB {
		t.Fatalf("beta changed after alpha reserve: %+v want %+v", afterB, adminB)
	}

	settleBody := fmt.Sprintf(`{"reservationId":%q,"callId":"budget-call","attemptId":"1","cents":15}`, reserved.ID)
	status, raw = env.authed(t, http.MethodPost, "/api/v1/factory/"+alpha.ID+"/invocations/"+inv.Row.ID+"/budget/settle", settleBody)
	if status != http.StatusOK {
		t.Fatalf("settle %d %s", status, raw)
	}

	spentA := getBudget(t, env, env.apiKey, "alpha", http.StatusOK)
	spentB := getBudget(t, env, env.apiKey, "beta", http.StatusOK)
	if spentA.SpentCents != 15 || spentA.ReservedCents != 0 || spentA.CeilingCents != 1800 {
		t.Fatalf("alpha after settle %+v", spentA)
	}
	if spentB != adminB {
		t.Fatalf("beta changed after alpha settle: %+v want %+v", spentB, adminB)
	}
}

func TestFactoryBudgetRouteMissingRowIs404(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{
		definition: func(t *testing.T) string { return t.TempDir() },
		configure: func(cfg *Config) {
			cfg.DefinitionSource = "api"
			appMode(t)(cfg)
		},
	})
	pushBudgetFactory(t, env, "alpha", 1800)
	known := getBudget(t, env, env.apiKey, "alpha", http.StatusOK)
	if known.CeilingCents != 1800 || known.SpentCents != 0 || known.ReservedCents != 0 {
		t.Fatalf("known factory %+v", known)
	}

	files := namedFactoryFiles("nobudget", "nobudget")
	got, err := env.factoryClient().PushDefinition(context.Background(), "nobudget", api.DefinitionPushRequest{
		Generation: 1,
		Files:      files,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Valid || got.PublishedGeneration != 1 {
		t.Fatalf("push nobudget %+v", got)
	}
	status, body := budgetDo(t, env, env.apiKey, http.MethodGet, "/api/v1/factory/nobudget/budget")
	if status != http.StatusNotFound {
		t.Fatalf("missing row status %d body %s", status, body)
	}
}

func pushBudgetFactory(t *testing.T, env *env, name string, ceiling int64) {
	t.Helper()
	files := namedFactoryFiles(name, name)
	files[0].Content = files[0].Content + fmt.Sprintf("budget:\n  ceilingCents: %d\n", ceiling)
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

func getBudget(t *testing.T, env *env, key, name string, want int) factoryBudget {
	t.Helper()
	status, body := budgetDo(t, env, key, http.MethodGet, "/api/v1/factory/"+name+"/budget")
	if status != want {
		t.Fatalf("GET %s budget status %d body %s", name, status, body)
	}
	var row factoryBudget
	if err := json.Unmarshal(body, &row); err != nil {
		t.Fatal(err)
	}
	return row
}

func budgetDo(t *testing.T, env *env, key, method, path string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, env.base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, raw
}

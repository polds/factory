package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

type budgetBackend struct {
	*scopeBackend
	budgets map[string]FactoryBudget
}

func newBudgetBackend() *budgetBackend {
	base := newScopeBackend()
	base.keys["key-a"] = "fac_a"
	return &budgetBackend{
		scopeBackend: base,
		budgets: map[string]FactoryBudget{
			"fac_a": {CeilingCents: 1800, SpentCents: 40, ReservedCents: 15},
			"fac_b": {CeilingCents: 900, SpentCents: 7, ReservedCents: 3},
		},
	}
}

func (b *budgetBackend) FactoryBudget(_ context.Context, nameOrID string) (FactoryBudget, error) {
	id, err := b.ResolveFactoryID(context.Background(), nameOrID)
	if err != nil {
		return FactoryBudget{}, err
	}
	row, ok := b.budgets[id]
	if !ok {
		return FactoryBudget{}, ErrNotFound
	}
	return row, nil
}

func TestFactoryBudgetAdminReadsEachFactory(t *testing.T) {
	h := NewHandler(newBudgetBackend(), testAPIKey, nil)

	res := call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", apiHeaders())
	got := decode[FactoryBudget](t, res, http.StatusOK)
	if got.CeilingCents != 1800 || got.SpentCents != 40 || got.ReservedCents != 15 {
		t.Fatalf("factory a %+v", got)
	}

	res = call(t, h, http.MethodGet, "/api/v1/factory/b/budget", "", apiHeaders())
	got = decode[FactoryBudget](t, res, http.StatusOK)
	if got.CeilingCents != 900 || got.SpentCents != 7 || got.ReservedCents != 3 {
		t.Fatalf("factory b %+v", got)
	}

	res = call(t, h, http.MethodGet, "/api/v1/factory/fac_a/budget", "", apiHeaders())
	got = decode[FactoryBudget](t, res, http.StatusOK)
	if got.CeilingCents != 1800 || got.SpentCents != 40 || got.ReservedCents != 15 {
		t.Fatalf("factory a by id %+v", got)
	}
}

func TestFactoryBudgetScopedKeyReadsOwnFactory(t *testing.T) {
	h := NewHandler(newBudgetBackend(), testAPIKey, nil)
	hdr := map[string]string{"Authorization": "Bearer key-a"}

	res := call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", hdr)
	got := decode[FactoryBudget](t, res, http.StatusOK)
	if got.CeilingCents != 1800 || got.SpentCents != 40 || got.ReservedCents != 15 {
		t.Fatalf("scoped a %+v", got)
	}
}

func TestFactoryBudgetScopedKeyOnOtherFactoryIsEmpty404(t *testing.T) {
	h := NewHandler(newBudgetBackend(), testAPIKey, nil)
	hdr := map[string]string{"Authorization": "Bearer key-a"}

	res := call(t, h, http.MethodGet, "/api/v1/factory/b/budget", "", hdr)
	if res.status != http.StatusNotFound || len(res.body) != 0 {
		t.Fatalf("status %d body %q", res.status, res.body)
	}
}

func TestFactoryBudgetMissingKeyIs401(t *testing.T) {
	h := NewHandler(newBudgetBackend(), testAPIKey, nil)

	res := call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", nil)
	if res.status != http.StatusUnauthorized {
		t.Fatalf("no key status %d body %s", res.status, res.body)
	}
	assertProblem(t, res)

	res = call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", map[string]string{"Authorization": "Bearer wrong"})
	if res.status != http.StatusUnauthorized {
		t.Fatalf("bad key status %d body %s", res.status, res.body)
	}
	assertProblem(t, res)
}

func TestFactoryBudgetUnknownFactoryIs404(t *testing.T) {
	h := NewHandler(newBudgetBackend(), testAPIKey, nil)

	res := call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", apiHeaders())
	got := decode[FactoryBudget](t, res, http.StatusOK)
	if got.CeilingCents != 1800 || got.SpentCents != 40 || got.ReservedCents != 15 {
		t.Fatalf("known factory %+v", got)
	}

	res = call(t, h, http.MethodGet, "/api/v1/factory/missing/budget", "", apiHeaders())
	if res.status != http.StatusNotFound {
		t.Fatalf("status %d body %s", res.status, res.body)
	}
	assertProblem(t, res)
}

func TestFactoryBudgetMissingRowIs404(t *testing.T) {
	backend := newBudgetBackend()
	delete(backend.budgets, "fac_a")
	h := NewHandler(backend, testAPIKey, nil)

	res := call(t, h, http.MethodGet, "/api/v1/factory/b/budget", "", apiHeaders())
	got := decode[FactoryBudget](t, res, http.StatusOK)
	if got.CeilingCents != 900 || got.SpentCents != 7 || got.ReservedCents != 3 {
		t.Fatalf("known factory %+v", got)
	}

	res = call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", apiHeaders())
	if res.status != http.StatusNotFound {
		t.Fatalf("status %d body %s", res.status, res.body)
	}
	assertProblem(t, res)
}

func TestFactoryBudgetJSONFieldNames(t *testing.T) {
	h := NewHandler(newBudgetBackend(), testAPIKey, nil)
	res := call(t, h, http.MethodGet, "/api/v1/factory/a/budget", "", apiHeaders())
	if res.status != http.StatusOK {
		t.Fatalf("status %d body %s", res.status, res.body)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(res.body, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"ceilingCents", "spentCents", "reservedCents"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("missing %s in %s", key, res.body)
		}
	}
}

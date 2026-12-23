package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/polds/factory/internal/coordination"
	"github.com/polds/factory/internal/store"
)

func TestReserveNativeRejectsForeignScopeIDs(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	factoryID, ownerInv, _, _ := openProof(t, h, "scope-owner", 1, 4, 2500)
	callerInv := insertNativeInvocation(t, h, factoryID, "scope-caller")
	ownerScopes := store.AncestorScopes(factoryID, ownerInv, "coordinator", "lead")
	if _, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: ownerInv, IdempotencyKey: "owner-hold", Cents: 25,
		ScopeIDs: ownerScopes, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	before := map[string]int64{}
	for _, id := range ownerScopes {
		before[id] = scopeReservedCents(t, h, id)
	}
	_, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: callerInv, IdempotencyKey: "foreign-hold", Cents: 10,
		ScopeIDs: []string{"invocation:" + ownerInv}, CeilingCents: 2500,
	})
	if err == nil {
		t.Fatal("foreign scopeIds accepted")
	}
	if !errors.Is(err, store.ErrScopeForbidden) {
		t.Fatalf("foreign scope err %v", err)
	}
	for _, id := range ownerScopes {
		if got := scopeReservedCents(t, h, id); got != before[id] {
			t.Fatalf("scope %s reserved %d want %d", id, got, before[id])
		}
	}
	owned, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: callerInv, IdempotencyKey: "own-hold", Cents: 10,
		ScopeIDs: []string{"invocation:" + callerInv}, CeilingCents: 2500,
	})
	if err != nil || owned.ID == "" {
		t.Fatalf("owned reserve %+v %v", owned, err)
	}

	otherFactory := "fac_scope_other"
	if _, err := h.raw.Exec(ctx, `
		INSERT INTO factories (id, name, schema_version, definition_source)
		VALUES ($1, 'scope-other', 'v1alpha1', 'test')`, otherFactory); err != nil {
		t.Fatal(err)
	}
	otherInv := insertNativeInvocation(t, h, otherFactory, "scope-other")
	_, err = coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: callerInv, IdempotencyKey: "cross-factory", Cents: 10,
		ScopeIDs: []string{"factory:" + otherFactory + ":" + otherInv}, CeilingCents: 2500,
	})
	if err == nil {
		t.Fatal("cross-factory scopeIds accepted")
	}
}

func scopeReservedCents(t *testing.T, h *harness, scopeID string) int64 {
	t.Helper()
	var n int64
	if err := h.raw.QueryRow(context.Background(), `SELECT reserved_cents FROM budget_scopes WHERE scope_id = $1`, scopeID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

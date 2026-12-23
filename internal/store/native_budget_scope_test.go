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
	otherScope := "factory:" + otherFactory + ":" + otherInv
	if _, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: otherInv, IdempotencyKey: "other-hold", Cents: 15,
		ScopeIDs: []string{otherScope}, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	otherBefore := scopeReservedCents(t, h, otherScope)
	_, err = coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: callerInv, IdempotencyKey: "cross-factory", Cents: 10,
		ScopeIDs: []string{otherScope}, CeilingCents: 2500,
	})
	if err == nil {
		t.Fatal("cross-factory scopeIds accepted")
	}
	if !errors.Is(err, store.ErrScopeForbidden) {
		t.Fatalf("cross-factory scope err %v", err)
	}
	if got := scopeReservedCents(t, h, otherScope); got != otherBefore {
		t.Fatalf("cross-factory scope reserved %d want %d", got, otherBefore)
	}
}

func TestReserveReplayRejectsForeignScopeIDs(t *testing.T) {
	h := newHarness(t, true)
	ctx := context.Background()
	factoryID, ownerInv, _, _ := openProof(t, h, "replay-owner", 1, 4, 2500)
	callerInv := insertNativeInvocation(t, h, factoryID, "replay-caller")
	owned := []string{"invocation:" + callerInv}
	if _, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: callerInv, IdempotencyKey: "replay-key", Cents: 10,
		ScopeIDs: owned, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	ownerScope := "invocation:" + ownerInv
	if _, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: ownerInv, IdempotencyKey: "owner-hold", Cents: 20,
		ScopeIDs: []string{ownerScope}, CeilingCents: 2500,
	}); err != nil {
		t.Fatal(err)
	}
	before := scopeReservedCents(t, h, ownerScope)
	_, err := coordination.ReserveAncestors(ctx, h.st, store.ReserveInput{
		InvocationID: callerInv, IdempotencyKey: "replay-key", Cents: 10,
		ScopeIDs: []string{ownerScope}, CeilingCents: 2500,
	})
	if err == nil {
		t.Fatal("replay with foreign scopeIds accepted")
	}
	if !errors.Is(err, store.ErrScopeForbidden) {
		t.Fatalf("replay foreign scope err %v", err)
	}
	if got := scopeReservedCents(t, h, ownerScope); got != before {
		t.Fatalf("replay mutated foreign scope reserved %d want %d", got, before)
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

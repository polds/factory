package api

import (
	"context"
	"net/http"
	"strings"
)

// FactoryBudget is the factory-wide ceiling row. Field names match the
// TF driver decode of GET /api/v1/factory/{name}/budget.
type FactoryBudget struct {
	CeilingCents  int64 `json:"ceilingCents"`
	SpentCents    int64 `json:"spentCents"`
	ReservedCents int64 `json:"reservedCents"`
}

// FactoryBudgetBackend reads one factory's budget row. A Backend that
// does not implement it answers 404. A factory with no budget row is
// ErrNotFound: the handler does not invent a ceiling.
type FactoryBudgetBackend interface {
	FactoryBudget(ctx context.Context, factoryNameOrID string) (FactoryBudget, error)
}

func (h *handler) handleGetFactoryBudget(w http.ResponseWriter, r *http.Request) {
	bb, ok := h.backend.(FactoryBudgetBackend)
	if !ok {
		writeProblem(w, http.StatusNotFound, "not found")
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		name = strings.TrimSpace(r.PathValue("uid"))
	}
	if name == "" {
		writeProblem(w, http.StatusBadRequest, "factory name is required")
		return
	}
	row, err := bb.FactoryBudget(r.Context(), name)
	if err != nil {
		h.writeBackendErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, row)
}

package conformance

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/store"
)

func TestRequestCeilingAboveDefinitionFailsBeforeQueue(t *testing.T) {
	called := false
	prev := noteQueueMint
	noteQueueMint = func() { called = true }
	t.Cleanup(func() { noteQueueMint = prev })

	_, err := openWriter(context.Background(), ChainInput{DefinitionCeiling: 100, Ceiling: 101})
	if err == nil || !strings.Contains(err.Error(), "exceeds definition budget.ceilingCents") {
		t.Fatalf("over-cap request: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}

	_, err = openWriter(context.Background(), ChainInput{DefinitionCeiling: 100, Ceiling: 0})
	if err == nil || !strings.Contains(err.Error(), "request ceilingCents is required") {
		t.Fatalf("missing request ceiling: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}

	_, err = openWriter(context.Background(), ChainInput{DefinitionCeiling: 0, Ceiling: 100})
	if err == nil || !strings.Contains(err.Error(), "definition budget.ceilingCents is required") {
		t.Fatalf("missing definition ceiling: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}

	if err := admitRequestCeiling(100, 100); err != nil {
		t.Fatal(err)
	}
	if err := admitRequestCeiling(100, 40); err != nil {
		t.Fatal(err)
	}
}

func TestLiveDriverHasNoCapConstant(t *testing.T) {
	root := moduleRootOr(t)
	driver := filepath.Join(root, "e2e", "conformance")
	entries, err := os.ReadDir(driver)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			continue
		}
		goSrc := strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go")
		if !goSrc && !strings.HasSuffix(name, ".sh") {
			continue
		}
		scanNoCap(t, filepath.Join(driver, name))
	}
	workflow := filepath.Join(root, ".github", "workflows", "conformance-live.yml")
	scanNoCap(t, workflow)
	raw, err := os.ReadFile(workflow)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ToLower(string(raw))
	for _, token := range []string{
		"dreaming", "dreamd", "northstar", "nils-aaberg", "beatriz-salgado",
		"viktor-halas", "oskar-lindgren", "tobias-lindqvist",
	} {
		if strings.Contains(text, token) {
			t.Errorf("workflow names %s", token)
		}
	}
}

func TestConfirmOtherThanFactoryLiveRefuses(t *testing.T) {
	row := checkP12(World{Confirm: "factory-live-454", Mode: "preflight", Allowlist: "pass"})
	if row.Pass || row.Detail != "confirm" {
		t.Fatalf("confirm %+v", row)
	}
	root := moduleRootOr(t)
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "conformance-live.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `[[ "${CONFIRM}" != "factory-live" ]]`) {
		t.Fatal("workflow confirm guard missing")
	}
}

func TestDraftCreateRefusesNonDraft(t *testing.T) {
	body := []byte(`{"number":9,"html_url":"https://example.test/pull/9","draft":false,"head":{"sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","ref":"factory/draft-artifact"}}`)
	err := requireDraftCreate(body, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err == nil || !strings.Contains(err.Error(), "not a draft") {
		t.Fatalf("non-draft: %v", err)
	}
	match := []byte(`{"number":9,"html_url":"https://example.test/pull/9","draft":true,"head":{"sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","ref":"factory/draft-artifact"}}`)
	err = requireDraftCreate(match, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err == nil || !strings.Contains(err.Error(), "sha") {
		t.Fatalf("sha mismatch: %v", err)
	}
	if err := requireDraftCreate(match, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"); err != nil {
		t.Fatal(err)
	}
}

func TestPublisherHasNoMergeReadyLabelReview(t *testing.T) {
	root := moduleRootOr(t)
	raw, err := os.ReadFile(filepath.Join(root, "e2e", "conformance", "artifact.go"))
	if err != nil {
		t.Fatal(err)
	}
	body := betweenJobs(string(raw), "func pushDraft", "\nfunc ")
	for _, banned := range []string{"/merge", "ready_for_review", "/labels", "/reviews", "/comments"} {
		if strings.Contains(body, banned) {
			t.Fatalf("publisher calls %s", banned)
		}
	}
}

func TestBindLiveCeilingsAboveDefinition(t *testing.T) {
	t.Setenv("PRIMARY_CEILING_CENTS", "100")
	t.Setenv("FACTORY_REQUEST_CEILING_CENTS", "101")
	called := false
	prev := noteQueueMint
	noteQueueMint = func() { called = true }
	t.Cleanup(func() { noteQueueMint = prev })
	_, err := bindLiveCeilings(100, "FACTORY_REQUEST_CEILING_CENTS", "PRIMARY_CEILING_CENTS")
	if err == nil || !strings.Contains(err.Error(), "exceeds definition budget.ceilingCents") {
		t.Fatalf("live request above definition: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}
}

func TestTwoDefinitionsKeepTheirOwnRoster(t *testing.T) {
	left := definition.NativeTree{
		Implementer: "writer", Reviewer: "checker",
		Personas: []definition.NativePersona{
			{Name: "lead"},
			{Name: "writer", ReportsTo: "lead"},
			{Name: "checker", ReportsTo: "lead"},
		},
	}
	right := definition.NativeTree{
		Implementer: "maker", Reviewer: "auditor",
		Personas: []definition.NativePersona{
			{Name: "root"},
			{Name: "lead", ReportsTo: "root"},
			{Name: "maker", ReportsTo: "lead"},
			{Name: "auditor", ReportsTo: "root"},
		},
	}
	leftChain, err := seatsBelow(left, left.Implementer, "lead")
	if err != nil || len(leftChain) != 1 || leftChain[0] != "writer" {
		t.Fatalf("left %+v %v", leftChain, err)
	}
	rightChain, err := seatsBelow(right, right.Implementer, "root")
	if err != nil || len(rightChain) != 2 || rightChain[0] != "lead" || rightChain[1] != "maker" {
		t.Fatalf("right %+v %v", rightChain, err)
	}
	model, err := factoryModel(definition.Factory{
		AgentDefaults: definition.AgentDefaults{Model: "model-a"},
		Inference:     &definition.Inference{Rates: &definition.InferenceRates{Models: []definition.ModelRate{{Name: "first/in-rates"}, {Name: "model-a"}}}},
	})
	if err != nil || model != "model-a" {
		t.Fatal(model, err)
	}
	title, err := factoryTitle(definition.Factory{Publish: &definition.Publish{Title: "alpha draft"}})
	if err != nil || title != "alpha draft" {
		t.Fatal(title, err)
	}
	if _, err := factoryModel(definition.Factory{}); err == nil {
		t.Fatal("missing model was accepted")
	}
}

func TestLivePlanMissingModel(t *testing.T) {
	roster := definition.NativeTree{
		Implementer: "writer", Reviewer: "checker",
		Personas: []definition.NativePersona{
			{Name: "lead"},
			{Name: "writer", ReportsTo: "lead"},
			{Name: "checker", ReportsTo: "lead"},
		},
	}
	called := false
	prev := noteQueueMint
	noteQueueMint = func() { called = true }
	t.Cleanup(func() { noteQueueMint = prev })
	_, err := openWriter(context.Background(), ChainInput{
		DefinitionCeiling: 100, Ceiling: 100, Tree: roster,
		Model: "", Title: "t", Goal: "FACTORY_EVIDENCE_MUTATION",
	})
	if err == nil || !strings.Contains(err.Error(), "agentDefaults.model is required") {
		t.Fatalf("missing model: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}
}

func TestModelAbsentFromRates(t *testing.T) {
	called := false
	prev := noteQueueMint
	noteQueueMint = func() { called = true }
	t.Cleanup(func() { noteQueueMint = prev })
	_, err := factoryModel(definition.Factory{
		AgentDefaults: definition.AgentDefaults{Model: "declared/model"},
		Inference:     &definition.Inference{Rates: &definition.InferenceRates{Models: []definition.ModelRate{{Name: "first/in-rates"}}}},
	})
	if err == nil || !strings.Contains(err.Error(), "not in inference.rates") {
		t.Fatalf("unpriced model: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}
}

func TestDeclaredModelIgnoresRatesOrder(t *testing.T) {
	model, err := factoryModel(definition.Factory{
		AgentDefaults: definition.AgentDefaults{Model: "declared/model"},
		Inference: &definition.Inference{Rates: &definition.InferenceRates{Models: []definition.ModelRate{
			{Name: "first/in-rates"},
			{Name: "declared/model"},
		}}},
	})
	if err != nil || model != "declared/model" {
		t.Fatalf("model %q %v", model, err)
	}
}

func TestLiveIsolationViolationFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"visible"}`)
	}))
	t.Cleanup(srv.Close)
	if err := empty404(context.Background(), srv.URL, "fk_scoped", "run-other"); err == nil {
		t.Fatal("non-empty cross-factory read was a pass")
	}
	if err := proveLiveIsolation(context.Background(), srv.URL, nil, ChainResult{}, ChainResult{}, 1, 1); err == nil {
		t.Fatal("missing runs passed isolation")
	}
	err := isolationBudgets(
		store.FactoryBudget{},
		store.FactoryBudget{ReservedCents: 1, SpentCents: 1},
		store.FactoryBudget{},
		store.FactoryBudget{ReservedCents: 1},
		100,
	)
	if err == nil || !strings.Contains(err.Error(), "charge changed the other factory budget") {
		t.Fatalf("budget change: %v", err)
	}
}

func TestBindLiveCeilingsRejectsBadRequest(t *testing.T) {
	t.Setenv("PRIMARY_CEILING_CENTS", "100")
	for _, raw := range []string{"", "0", "nope"} {
		t.Setenv("FACTORY_REQUEST_CEILING_CENTS", raw)
		called := false
		prev := noteQueueMint
		noteQueueMint = func() { called = true }
		t.Cleanup(func() { noteQueueMint = prev })
		_, err := bindLiveCeilings(100, "FACTORY_REQUEST_CEILING_CENTS", "PRIMARY_CEILING_CENTS")
		if err == nil || !strings.Contains(err.Error(), "FACTORY_REQUEST_CEILING_CENTS is required") {
			t.Fatalf("%q: %v", raw, err)
		}
		if called {
			t.Fatal("queue or mint seam ran")
		}
	}
}

func TestValidateRefusesMissingCeiling(t *testing.T) {
	dir, head, parent := makeBundle(t, map[string]string{"oracle/tenant_test.go": "package oracle\n"})
	t.Setenv("ROLE_PIN", parent)
	t.Setenv("FACTORY_EVIDENCE_PACKAGE", "oracle")
	t.Setenv("FACTORY_PIN_DIR", "")
	writeBundleManifest(t, dir, head, parent)
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(raw), `"ceilingCents": 2500`, `"ceilingCents": 0`, 1)
	if next == string(raw) {
		t.Fatal("manifest had no ceiling to clear")
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateChainArtifact(dir); err == nil || !strings.Contains(err.Error(), "ceiling is missing") {
		t.Fatalf("zero manifest ceiling: %v", err)
	}
}

var capConstant = regexp.MustCompile(`(^|[^0-9])2500([^0-9]|$)`)

func scanNoCap(t *testing.T, path string) {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "$25") || capConstant.Match(body) {
		t.Errorf("%s contains a 2500 or $25 cap constant", path)
	}
}

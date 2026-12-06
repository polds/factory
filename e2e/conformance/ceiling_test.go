package conformance

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestRequestCeilingAboveDefinitionFailsBeforeQueue(t *testing.T) {
	called := false
	prev := noteQueueMint
	noteQueueMint = func() { called = true }
	t.Cleanup(func() { noteQueueMint = prev })

	_, err := openViktor(context.Background(), ChainInput{DefinitionCeiling: 100, Ceiling: 101})
	if err == nil || !strings.Contains(err.Error(), "exceeds definition budget.ceilingCents") {
		t.Fatalf("over-cap request: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}

	_, err = openViktor(context.Background(), ChainInput{DefinitionCeiling: 100, Ceiling: 0})
	if err == nil || !strings.Contains(err.Error(), "request ceilingCents is required") {
		t.Fatalf("missing request ceiling: %v", err)
	}
	if called {
		t.Fatal("queue or mint seam ran")
	}

	_, err = openViktor(context.Background(), ChainInput{DefinitionCeiling: 0, Ceiling: 100})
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

func TestReadDefsRefusesMissingCeiling(t *testing.T) {
	root := moduleRootOr(t)
	primary := t.TempDir()
	second := t.TempDir()
	if err := copyDir(filepath.Join(root, "examples", "dreaming-definition"), primary); err != nil {
		t.Fatal(err)
	}
	if err := copyDir(filepath.Join(root, "examples", "widget-factory"), second); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(primary, "factory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	next := strings.Replace(string(raw), "budget:\n  ceilingCents: 2500\n", "", 1)
	if next == string(raw) {
		t.Fatal("budget block missing from the fixture")
	}
	if err := os.WriteFile(filepath.Join(primary, "factory.yaml"), []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	err = ReadDefs(primary, second)
	if err == nil || !strings.Contains(err.Error(), "budget.ceilingCents is required") {
		t.Fatalf("omitted ceiling: %v", err)
	}
}

func TestValidateRefusesMissingCeiling(t *testing.T) {
	dir, head, parent := makeBundle(t, map[string]string{"oracle/tenant_test.go": "package oracle\n"})
	t.Setenv("DREAMING_PIN", parent)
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

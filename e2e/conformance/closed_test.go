package conformance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/polds/factory/internal/api"
)

func TestUnsetAndMalformedInputsFail(t *testing.T) {
	t.Setenv("FACTORY_PUBLISH_DRAFT_REPO", "")
	t.Setenv("ROLE_REPO", "example/widget")
	if _, err := activeRepo(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_PUBLISH_DRAFT_REPO") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_PUBLISH_DRAFT_REPO", "not a repo")
	if _, err := activeRepo(); err == nil || !strings.Contains(err.Error(), "malformed FACTORY_PUBLISH_DRAFT_REPO") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_ROLE_SOURCE_REPO", "")
	if _, err := roleRepo(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_ROLE_SOURCE_REPO") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_ROLE_SOURCE_REPO", "one")
	if _, err := roleRepo(); err == nil || !strings.Contains(err.Error(), "malformed FACTORY_ROLE_SOURCE_REPO") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_EVIDENCE_PACKAGE", "")
	if _, err := configuredPackage(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_EVIDENCE_PACKAGE") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_EVIDENCE_MUTATION", "")
	if _, err := configuredMutation(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_EVIDENCE_MUTATION") {
		t.Fatal(err)
	}

	t.Setenv("FACTORY_REF_PREFIX", "")
	if _, err := activeRefPrefix(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_REF_PREFIX") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_REF_PREFIX", "refs/heads/main")
	if _, err := activeRefPrefix(); err == nil || !strings.Contains(err.Error(), "malformed FACTORY_REF_PREFIX") {
		t.Fatal(err)
	}

	t.Setenv("FACTORY_ISSUE_KEY", "")
	if _, err := activeIssueNumber(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_ISSUE_KEY") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_ISSUE_KEY", "454")
	if _, err := activeIssueNumber(); err == nil || !strings.Contains(err.Error(), "malformed FACTORY_ISSUE_KEY") {
		t.Fatal(err)
	}

	t.Setenv("ROLE_PIN", "")
	t.Setenv("DREAMING_PIN", "")
	if _, err := readPin(); err == nil || !strings.Contains(err.Error(), "missing ROLE_PIN") {
		t.Fatal(err)
	}
	t.Setenv("ROLE_PIN", "abcd")
	if _, err := readPin(); err == nil || !strings.Contains(err.Error(), "malformed ROLE_PIN") {
		t.Fatal(err)
	}
	t.Setenv("ROLE_PIN", "")
	t.Setenv("DREAMING_PIN", "nope")
	if _, err := readPin(); err == nil || !strings.Contains(err.Error(), "malformed DREAMING_PIN") {
		t.Fatal(err)
	}
}

func TestRoleBlobsOneShape(t *testing.T) {
	root := moduleRootOr(t)
	dream := filepath.Join(root, "examples", "dreaming-definition")
	widget := filepath.Join(root, "examples", "widget-factory")
	_, left, err := loadFactoryPins(dream)
	if err != nil {
		t.Fatal(err)
	}
	_, right, err := loadFactoryPins(widget)
	if err != nil {
		t.Fatal(err)
	}
	flat := `{"org/roster.yaml":"` + left.Blobs["org/roster.yaml"] + `"}`
	if _, err := primaryBlobs(flat); err == nil || !strings.Contains(err.Error(), "role_blobs") {
		t.Fatal(err)
	}
	if err := matchRoleBlobs(flat, left, right); err == nil {
		t.Fatal("flat role_blobs was accepted")
	}
	missingSecond := `{"primary":` + mustJSON(t, left.Blobs) + `}`
	if _, err := primaryBlobs(missingSecond); err == nil {
		t.Fatal("missing second map was accepted")
	}
	if err := matchRoleBlobs(missingSecond, left, right); err == nil {
		t.Fatal("missing second map passed match")
	}
	wrong := map[string]string{}
	for path, id := range right.Blobs {
		wrong[path] = id
	}
	for path := range wrong {
		wrong[path] = strings.Repeat("ab", 20)
		break
	}
	mismatched := `{"primary":` + mustJSON(t, left.Blobs) + `,"second":` + mustJSON(t, wrong) + `}`
	if err := matchRoleBlobs(mismatched, left, right); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatal(err)
	}
	ok := `{"primary":` + mustJSON(t, left.Blobs) + `,"second":` + mustJSON(t, right.Blobs) + `}`
	got, err := primaryBlobs(ok)
	if err != nil || got["org/roster.yaml"] != left.Blobs["org/roster.yaml"] {
		t.Fatal(err)
	}
	if err := matchRoleBlobs(ok, left, right); err != nil {
		t.Fatal(err)
	}
	var world World
	world.RoleSource = "role"
	world.WantRoleSource = "role"
	world.CheckoutHead = left.Commit
	world.Pin = left.Commit
	world.BlobWant = got
	world.BlobGot = got
	if row := checkP5(world); !row.Pass {
		t.Fatalf("documented form failed preflight: %+v", row)
	}
	empty := World{RoleSource: "role", WantRoleSource: "role", CheckoutHead: left.Commit, Pin: left.Commit, BlobWant: map[string]string{}}
	if row := checkP5(empty); row.Pass || !strings.Contains(row.Detail, "role_blobs count") {
		t.Fatalf("empty map passed: %+v", row)
	}
}

func TestEmptyPrefixFailsP14(t *testing.T) {
	world := World{
		AuthFormOK: true, LsRemoteOK: true, PullsStatus: 200,
		RemoteRefs: []string{"refs/heads/" + RefPrefix + "deadbeef"},
		PullHeads:  []string{RefPrefix + "closed"},
	}
	row := checkP14(world)
	if row.Pass || strings.Contains(row.Detail, RefPrefix) || row.Detail != "ref prefix is unset" {
		t.Fatalf("empty prefix %+v", row)
	}
}

func TestPrimaryNameRequired(t *testing.T) {
	fac := []api.Factory{{ID: "fac_a", Name: "first"}, {ID: "fac_b", Name: "second"}}
	t.Setenv("FACTORY_PRIMARY_NAME", "")
	if _, err := chooseFactory(fac); err == nil || !strings.Contains(err.Error(), "missing FACTORY_PRIMARY_NAME") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_PRIMARY_NAME", "second")
	got, err := chooseFactory(fac)
	if err != nil || got.ID != "fac_b" {
		t.Fatalf("chose %+v %v", got, err)
	}
	t.Setenv("FACTORY_PRIMARY_NAME", "missing")
	if _, err := chooseFactory(fac); err == nil || !strings.Contains(err.Error(), "missing factory") {
		t.Fatal(err)
	}
}

func TestEvidencePackageRequired(t *testing.T) {
	t.Setenv("FACTORY_EVIDENCE_PACKAGE", "")
	t.Setenv("FACTORY_EVIDENCE_MUTATION", "oracle/tenant_test.go")
	if _, err := configuredPackage(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_EVIDENCE_PACKAGE") {
		t.Fatal(err)
	}
	t.Setenv("FACTORY_EVIDENCE_PACKAGE", "oracle")
	t.Setenv("FACTORY_EVIDENCE_MUTATION", "")
	if _, err := configuredMutation(); err == nil || !strings.Contains(err.Error(), "missing FACTORY_EVIDENCE_MUTATION") {
		t.Fatal(err)
	}
	got, err := configuredMutation()
	if err == nil {
		t.Fatalf("derived mutation %q", got)
	}
}

func TestLiveDefinitionsFailClosed(t *testing.T) {
	if _, _, err := loadFactoryPins(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing definition was accepted")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "factory.yaml"), []byte("name: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadFactoryPins(dir); err == nil {
		t.Fatal("invalid definition was accepted")
	}
	t.Setenv("FACTORY_DEFINITION", "")
	t.Setenv("FACTORY_SECOND_DEFINITION", "")
	if _, _, err := loadFactoryPins(os.Getenv("FACTORY_DEFINITION")); err == nil {
		t.Fatal("unset definition was accepted")
	}
}

func mustJSON(t *testing.T, blobs map[string]string) string {
	t.Helper()
	var b strings.Builder
	b.WriteByte('{')
	first := true
	for path, id := range blobs {
		if !first {
			b.WriteByte(',')
		}
		first = false
		b.WriteString(`"` + path + `":"` + id + `"`)
	}
	b.WriteByte('}')
	return b.String()
}

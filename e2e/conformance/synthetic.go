package conformance

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/polds/factory/internal/definition"
)

// SeatFile is the seat list declared by one definition.
type SeatFile struct {
	ProofRoot    string
	Implementer  string
	Reviewer     string
	Roster       string
	PathTemplate string
	Files        []string
	Seats        []string
	Purpose      string
	PublishRepo  string
	Model        string
}

func seatsFromFactory(factory definition.Factory) (SeatFile, error) {
	doc := SeatFile{Purpose: "work"}
	if factory.Native == nil || factory.Native.Root == "" || factory.Native.Implementer == "" || factory.Native.Reviewer == "" || len(factory.Native.Seats) == 0 {
		return SeatFile{}, fmt.Errorf("native.root is required")
	}
	doc.ProofRoot = factory.Native.Root
	doc.Implementer = factory.Native.Implementer
	doc.Reviewer = factory.Native.Reviewer
	doc.Seats = append([]string{}, factory.Native.Seats...)
	if factory.RoleSource == nil || factory.RoleSource.Roster.Path == "" || factory.RoleSource.Seats.PathTemplate == "" || len(factory.RoleSource.Seats.Files) == 0 {
		return SeatFile{}, fmt.Errorf("role source paths are required")
	}
	doc.Roster = factory.RoleSource.Roster.Path
	doc.PathTemplate = factory.RoleSource.Seats.PathTemplate
	doc.Files = append([]string{}, factory.RoleSource.Seats.Files...)
	if factory.Publish != nil && factory.Publish.Repo != nil {
		doc.PublishRepo = factory.Publish.Repo.Owner + "/" + factory.Publish.Repo.Name
	}
	model, err := factoryModel(factory)
	if err != nil {
		return SeatFile{}, err
	}
	doc.Model = model
	return doc, nil
}

// LoadTree loads a committed role checkout using the definition's own seats.
func LoadTree(dir string, factory definition.Factory) (definition.NativeTree, string, map[string]string, error) {
	pin, err := gitOut(dir, "rev-parse", "HEAD")
	if err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	seats, err := seatsFromFactory(factory)
	if err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	rosterRel := seats.Roster
	files := seats.Files
	slugs := seats.Seats
	blobs := map[string]string{}
	bodies := map[string][]byte{}
	read := func(rel string) ([]byte, error) {
		body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, err
		}
		bodies[rel] = body
		blobs[rel] = gitBlobID(body)
		return body, nil
	}
	if _, err := read(rosterRel); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	pins := map[string]map[string]definition.PinnedFile{}
	for _, slug := range slugs {
		pins[slug] = map[string]definition.PinnedFile{}
		for _, name := range files {
			rel := strings.NewReplacer("{slug}", slug, "{file}", name).Replace(seats.PathTemplate)
			body, err := read(rel)
			if err != nil {
				return definition.NativeTree{}, "", nil, err
			}
			sum := sha256.Sum256(body)
			pins[slug][name] = definition.PinnedFile{
				SHA256: hex.EncodeToString(sum[:]), GitBlob: blobs[rel], Size: len(body),
			}
		}
	}
	roster := bodies[rosterRel]
	sum := sha256.Sum256(roster)
	root := seats.ProofRoot
	if root == "" {
		return definition.NativeTree{}, "", nil, fmt.Errorf("native.root is required")
	}
	tree, err := definition.LoadPinnedRoles(definition.PinnedRoles{
		Root: dir, SourceCommit: pin,
		RosterSHA256: hex.EncodeToString(sum[:]), RosterGitBlob: blobs[rosterRel],
		Slugs: slugs, ProofRoot: root, Files: pins,
		Layout: seatLayout(rosterRel, seats.PathTemplate, files, root, seats.Implementer, seats.Reviewer),
	})
	if err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	return tree, pin, blobs, nil
}

const syntheticRoster = `agents:
  - slug: sponsor
    role: ceo
  - slug: lead
    role: manager
    reports_to: sponsor
  - slug: manager
    role: manager
    reports_to: lead
  - slug: worker
    role: general
    reports_to: manager
  - slug: checker
    role: general
    reports_to: lead
`

// SeatSlugs is the offline checkout's seat selection. sponsor stays in the
// roster and is not a seat.
var SeatSlugs = []string{"lead", "manager", "worker", "checker"}

// RoleFileNames are the four pinned files for each seat.
var RoleFileNames = []string{"AGENTS.md", "HEARTBEAT.md", "SOUL.md", "TOOLS.md"}

func seatLayout(roster, pathTemplate string, files []string, root, implementer, reviewer string) definition.RoleLayout {
	return definition.RoleLayout{
		RosterPath: roster, PathTemplate: pathTemplate,
		Files: append([]string{}, files...), MaxDepth: 2, AbsoluteMaxDepth: 8,
		Root: root, Implementer: implementer, Reviewer: reviewer,
	}
}

// BuildSynthetic writes a temp roster with synthetic seat text, commits it,
// and loads the frozen policy. File bodies are markers, not role bytes.
func BuildSynthetic(dir string) (definition.NativeTree, string, map[string]string, error) {
	return buildCheckout(dir, true)
}

// BuildLivePin commits the package and its database test harness. The
// writer's output file is not in the pin.
func BuildLivePin(dir string) (definition.NativeTree, string, map[string]string, error) {
	return buildCheckout(dir, false)
}

func buildCheckout(dir string, sentinel bool) (definition.NativeTree, string, map[string]string, error) {
	if err := os.MkdirAll(filepath.Join(dir, "org", "agents"), 0o755); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	rosterPath := filepath.Join(dir, "org", "roster.yaml")
	if err := os.WriteFile(rosterPath, []byte(syntheticRoster), 0o644); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	bodies := map[string][]byte{"org/roster.yaml": []byte(syntheticRoster)}
	for _, slug := range SeatSlugs {
		seatDir := filepath.Join(dir, "org", "agents", slug)
		if err := os.MkdirAll(seatDir, 0o755); err != nil {
			return definition.NativeTree{}, "", nil, err
		}
		for _, name := range RoleFileNames {
			rel := "org/agents/" + slug + "/" + name
			body := []byte("synthetic-seat-marker\n" + slug + "\n" + name + "\n")
			if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(rel)), body, 0o644); err != nil {
				return definition.NativeTree{}, "", nil, err
			}
			bodies[rel] = body
		}
	}
	if err := writePinHarness(dir, sentinel); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	if err := git(dir, "init", "-b", "main"); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	if err := git(dir, "config", "user.email", "factory@example.com"); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	if err := git(dir, "config", "user.name", "factory"); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	if err := git(dir, "add", "org", "oracle", "go.mod"); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	if err := git(dir, "commit", "-m", "synthetic seats"); err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	pin, err := gitOut(dir, "rev-parse", "HEAD")
	if err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	blobs := map[string]string{}
	pins := map[string]map[string]definition.PinnedFile{}
	for rel, body := range bodies {
		sum := sha256.Sum256(body)
		id := gitBlobID(body)
		blobs[rel] = id
		if rel == "org/roster.yaml" {
			continue
		}
		slug := strings.TrimPrefix(rel, "org/agents/")
		seat, name, _ := strings.Cut(slug, "/")
		if pins[seat] == nil {
			pins[seat] = map[string]definition.PinnedFile{}
		}
		pins[seat][name] = definition.PinnedFile{
			SHA256: hex.EncodeToString(sum[:]), GitBlob: id, Size: len(body),
		}
	}
	rosterSum := sha256.Sum256(bodies["org/roster.yaml"])
	tree, err := definition.LoadPinnedRoles(definition.PinnedRoles{
		Root:          dir,
		SourceCommit:  pin,
		RosterSHA256:  hex.EncodeToString(rosterSum[:]),
		RosterGitBlob: blobs["org/roster.yaml"],
		Slugs:         append([]string{}, SeatSlugs...),
		ProofRoot:     "lead",
		Files:         pins,
		Layout:        seatLayout("org/roster.yaml", "org/agents/{slug}/{file}", RoleFileNames, "lead", "worker", "checker"),
	})
	if err != nil {
		return definition.NativeTree{}, "", nil, err
	}
	return tree, pin, blobs, nil
}

func writePinHarness(dir string, sentinel bool) error {
	evidence := filepath.Join(dir, "oracle")
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		return err
	}
	wiring := "package oracle\n\nimport \"database/sql\"\n\n// Open is the pin's database test harness. The writer's tenant test is not here yet.\nfunc Open(dsn string) (*sql.DB, error) {\n\treturn sql.Open(\"postgres\", dsn)\n}\n"
	if err := os.WriteFile(filepath.Join(evidence, "db.go"), []byte(wiring), 0o644); err != nil {
		return err
	}
	mod := "module example.com/fixture\n\ngo 1.26.0\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(mod), 0o644); err != nil {
		return err
	}
	if !sentinel {
		return nil
	}
	body := "package oracle\n\nimport \"testing\"\n\nfunc TestTenantIsolation(t *testing.T) {\n\tif tenant() != \"factoryEvidencePass\" {\n\t\tt.Fatal(\"tenant\")\n\t}\n}\n\nfunc tenant() string { return \"factoryEvidencePass\" }\n"
	return os.WriteFile(filepath.Join(evidence, "tenant_test.go"), []byte(body), 0o644)
}

func gitBlobID(body []byte) string {
	h := sha1.New()
	_, _ = fmt.Fprintf(h, "blob %d\x00", len(body))
	_, _ = h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func git(dir string, args ...string) error {
	_, err := gitOut(dir, args...)
	return err
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_EMAIL=factory@example.com",
		"GIT_AUTHOR_NAME=factory",
		"GIT_COMMITTER_EMAIL=factory@example.com",
		"GIT_COMMITTER_NAME=factory",
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if len(text) > 200 {
			text = text[:200]
		}
		return "", fmt.Errorf("git %s: %s", args[0], text)
	}
	return strings.TrimSpace(string(out)), nil
}

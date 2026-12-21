package tf

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/polds/factory/internal/definition"
)

// roleBodyNames are seat documents. The driver never uploads them.
var roleBodyNames = map[string]struct{}{
	"ROLE.md":      {},
	"AGENTS.md":    {},
	"HEARTBEAT.md": {},
	"SOUL.md":      {},
	"TOOLS.md":     {},
	"agent.md":     {},
}

// Factory is the slice of a definition the driver is allowed to act on.
// Repo, issue key, ref prefix, and ceiling come from the file.
type Factory struct {
	Name       string
	Dir        string
	Repo       string
	IssueKey   string
	RefPrefix  string
	Ceiling    int64
	Files      []File
	MaxDepth   int
	AbsDepth   int
	Commit     string
	RosterSHA  string
	RosterBlob string
	Personas   []Persona
}

// Persona is one seat on the open. Files carry pins, not role bytes.
type Persona struct {
	Name        string
	ReportsTo   string
	SpawnableBy []string
	Role        string
	Files       []RolePin
}

// RolePin is one seat file pin from role-pins.json.
type RolePin struct {
	Name    string
	SHA256  string
	GitBlob string
}

// File is one definition document. Content is the file bytes, not a role body.
type File struct {
	Path    string
	Content string
}

func loadFactory(dir string) (Factory, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return Factory{}, fmt.Errorf("missing")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return Factory{}, fmt.Errorf("missing")
	}
	files, err := bundleFiles(dir)
	if err != nil {
		return Factory{}, err
	}
	tree, diags := definition.LoadDir(dir)
	if tree == nil {
		return Factory{}, fmt.Errorf("unreadable")
	}
	for _, d := range diags {
		if d.Severity == definition.SeverityError {
			return Factory{}, fmt.Errorf("%s", d.Message)
		}
	}
	f := tree.Factory
	if f.Budget == nil || f.Budget.CeilingCents < 1 {
		return Factory{}, fmt.Errorf("ceiling is missing")
	}
	repo, err := oneRepo(f.Repositories)
	if err != nil {
		return Factory{}, err
	}
	if f.Publish == nil || !f.Publish.Enabled || f.Publish.Repo == nil {
		return Factory{}, fmt.Errorf("publish is not enabled")
	}
	pub := f.Publish.Repo.Owner + "/" + f.Publish.Repo.Name
	if pub != repo {
		return Factory{}, fmt.Errorf("publish repo is not the listed repo")
	}
	if strings.TrimSpace(f.Publish.IssueKey) == "" || strings.TrimSpace(f.Publish.RefPrefix) == "" {
		return Factory{}, fmt.Errorf("publish issue key or ref prefix is missing")
	}
	if strings.TrimSpace(f.Name) == "" {
		return Factory{}, fmt.Errorf("name is missing")
	}
	personas, commit, rosterSHA, rosterBlob, err := loadPins(dir, f)
	if err != nil {
		return Factory{}, err
	}
	maxDepth, absDepth := 8, 8
	if f.Native != nil {
		if f.Native.Limits.MaxDepth > 0 {
			maxDepth = f.Native.Limits.MaxDepth
		}
		if f.Native.Limits.AbsoluteMaxDepth > 0 {
			absDepth = f.Native.Limits.AbsoluteMaxDepth
		}
	}
	return Factory{
		Name:       f.Name,
		Dir:        dir,
		Repo:       repo,
		IssueKey:   f.Publish.IssueKey,
		RefPrefix:  f.Publish.RefPrefix,
		Ceiling:    f.Budget.CeilingCents,
		Files:      files,
		MaxDepth:   maxDepth,
		AbsDepth:   absDepth,
		Commit:     commit,
		RosterSHA:  rosterSHA,
		RosterBlob: rosterBlob,
		Personas:   personas,
	}, nil
}

type pinFile struct {
	Commit string            `json:"commit"`
	Blobs  map[string]string `json:"blobs"`
	SHA256 map[string]string `json:"sha256"`
}

func loadPins(dir string, f definition.Factory) ([]Persona, string, string, string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "role-pins.json"))
	if err != nil {
		return nil, "", "", "", fmt.Errorf("role pins missing")
	}
	var pins pinFile
	if err := json.Unmarshal(raw, &pins); err != nil {
		return nil, "", "", "", fmt.Errorf("role pins unreadable")
	}
	if !hex40(pins.Commit) || f.RoleSource == nil || f.Native == nil || len(f.Native.Seats) == 0 || f.Native.Root == "" {
		return nil, "", "", "", fmt.Errorf("role pins incomplete")
	}
	rosterPath := f.RoleSource.Roster.Path
	rosterBlob, rosterSHA := pins.Blobs[rosterPath], pins.SHA256[rosterPath]
	if !hex40(rosterBlob) || !hex64(rosterSHA) {
		return nil, "", "", "", fmt.Errorf("roster pin missing")
	}
	root := f.Native.Root
	out := make([]Persona, 0, len(f.Native.Seats))
	for _, seat := range f.Native.Seats {
		persona := Persona{Name: seat, Role: seat, SpawnableBy: []string{}}
		if seat != root {
			persona.ReportsTo = root
			persona.SpawnableBy = []string{root}
		}
		for _, file := range f.RoleSource.Seats.Files {
			path := strings.ReplaceAll(f.RoleSource.Seats.PathTemplate, "{slug}", seat)
			path = strings.ReplaceAll(path, "{file}", file)
			blob, sum := pins.Blobs[path], pins.SHA256[path]
			if !hex40(blob) || !hex64(sum) {
				return nil, "", "", "", fmt.Errorf("seat pin missing")
			}
			persona.Files = append(persona.Files, RolePin{Name: file, SHA256: sum, GitBlob: blob})
		}
		if len(persona.Files) == 0 {
			return nil, "", "", "", fmt.Errorf("seat pin missing")
		}
		out = append(out, persona)
	}
	return out, pins.Commit, rosterSHA, rosterBlob, nil
}

func hex40(s string) bool { return hexLen(s, 40) }

func hex64(s string) bool { return hexLen(s, 64) }

func hexLen(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func oneRepo(repos []definition.Repository) (string, error) {
	if len(repos) != 1 || strings.TrimSpace(repos[0].Owner) == "" || strings.TrimSpace(repos[0].Name) == "" {
		return "", fmt.Errorf("repo is missing")
	}
	return repos[0].Owner + "/" + repos[0].Name, nil
}

func bundleFiles(dir string) ([]File, error) {
	var out []File
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink")
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if _, banned := roleBodyNames[name]; banned {
			return fmt.Errorf("role body")
		}
		if name != "factory.yaml" && name != "role-pins.json" {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		out = append(out, File{Path: filepath.ToSlash(rel), Content: string(body)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("missing")
	}
	return out, nil
}

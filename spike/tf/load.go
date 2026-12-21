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
	Name      string
	Dir       string
	Repo      string
	IssueKey  string
	RefPrefix string
	Ceiling   int64
	Files     []File
	RoleDir   string
	Layout    definition.RoleLayout
	Tree      definition.NativeTree
}

// File is one definition document. Content is the file bytes, not a role body.
type File struct {
	Path    string
	Content string
}

func loadFactory(dir, roleDir string) (Factory, error) {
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
	roleDir = strings.TrimSpace(roleDir)
	if roleDir == "" {
		return Factory{}, fmt.Errorf("role checkout missing")
	}
	native, layout, err := loadTree(dir, roleDir, f)
	if err != nil {
		return Factory{}, err
	}
	return Factory{
		Name:      f.Name,
		Dir:       dir,
		Repo:      repo,
		IssueKey:  f.Publish.IssueKey,
		RefPrefix: f.Publish.RefPrefix,
		Ceiling:   f.Budget.CeilingCents,
		Files:     files,
		RoleDir:   roleDir,
		Layout:    layout,
		Tree:      native,
	}, nil
}

type pinFile struct {
	Commit string            `json:"commit"`
	Blobs  map[string]string `json:"blobs"`
	SHA256 map[string]string `json:"sha256"`
}

func loadTree(defDir, roleDir string, f definition.Factory) (definition.NativeTree, definition.RoleLayout, error) {
	raw, err := os.ReadFile(filepath.Join(defDir, "role-pins.json"))
	if err != nil {
		return definition.NativeTree{}, definition.RoleLayout{}, fmt.Errorf("role pins missing")
	}
	var pins pinFile
	if err := json.Unmarshal(raw, &pins); err != nil {
		return definition.NativeTree{}, definition.RoleLayout{}, fmt.Errorf("role pins unreadable")
	}
	if f.RoleSource == nil || f.Native == nil || len(f.Native.Seats) == 0 || pins.Commit == "" {
		return definition.NativeTree{}, definition.RoleLayout{}, fmt.Errorf("role pins incomplete")
	}
	layout := definition.RoleLayout{
		RosterPath:       f.RoleSource.Roster.Path,
		PathTemplate:     f.RoleSource.Seats.PathTemplate,
		Files:            append([]string{}, f.RoleSource.Seats.Files...),
		MaxDepth:         f.Native.Limits.MaxDepth,
		AbsoluteMaxDepth: f.Native.Limits.AbsoluteMaxDepth,
		Root:             f.Native.Root,
		Implementer:      f.Native.Implementer,
		Reviewer:         f.Native.Reviewer,
	}
	rosterSHA, rosterBlob := pins.SHA256[layout.RosterPath], pins.Blobs[layout.RosterPath]
	files := map[string]map[string]definition.PinnedFile{}
	for _, seat := range f.Native.Seats {
		files[seat] = map[string]definition.PinnedFile{}
		for _, name := range layout.Files {
			rel, ok := definition.ExpandRolePath(layout, seat, name)
			if !ok {
				return definition.NativeTree{}, definition.RoleLayout{}, fmt.Errorf("seat pin missing")
			}
			body, err := os.ReadFile(filepath.Join(roleDir, rel))
			if err != nil {
				return definition.NativeTree{}, definition.RoleLayout{}, fmt.Errorf("role checkout missing")
			}
			files[seat][name] = definition.PinnedFile{SHA256: pins.SHA256[rel], GitBlob: pins.Blobs[rel], Size: len(body)}
		}
	}
	tree, err := definition.LoadPinnedRoles(definition.PinnedRoles{
		Root: roleDir, SourceCommit: pins.Commit, RosterSHA256: rosterSHA, RosterGitBlob: rosterBlob,
		Slugs: append([]string{}, f.Native.Seats...), Layout: layout, Files: files,
	})
	if err != nil {
		return definition.NativeTree{}, definition.RoleLayout{}, fmt.Errorf("role pins do not match the checkout")
	}
	return tree, layout, nil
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

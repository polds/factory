package tf

import (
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
	return Factory{
		Name:      f.Name,
		Dir:       dir,
		Repo:      repo,
		IssueKey:  f.Publish.IssueKey,
		RefPrefix: f.Publish.RefPrefix,
		Ceiling:   f.Budget.CeilingCents,
		Files:     files,
	}, nil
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

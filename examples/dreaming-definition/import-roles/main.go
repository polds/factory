// Command import-roles writes role paths and git blob ids for one definition.
// It does not copy role file bodies into the output. factoryd does not call it.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/polds/factory/internal/definition"
)

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: import-roles <definition-dir> <checkout> <role-pins.json>")
		os.Exit(2)
	}
	if err := writePins(os.Args[1], os.Args[2], os.Args[3]); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

func writePins(defDir, checkout, outPath string) error {
	tree, diags := definition.LoadDir(defDir)
	if tree == nil || tree.Factory.RoleSource == nil || tree.Factory.Native == nil {
		return fmt.Errorf("definition %s", defDir)
	}
	for _, diag := range diags {
		if diag.Severity == definition.SeverityError {
			return fmt.Errorf("%s:%d: %s", diag.File, diag.Line, diag.Message)
		}
	}
	source := tree.Factory.RoleSource
	commit, err := gitOut(checkout, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if len(commit) != 40 {
		return fmt.Errorf("checkout HEAD is not a commit")
	}
	blobs := map[string]string{}
	paths := []string{source.Roster.Path}
	for _, slug := range tree.Factory.Native.Seats {
		for _, name := range source.Seats.Files {
			rel := source.Seats.PathTemplate
			rel = strings.ReplaceAll(rel, "{slug}", slug)
			rel = strings.ReplaceAll(rel, "{file}", name)
			paths = append(paths, rel)
		}
	}
	for _, rel := range paths {
		if rel == "" || strings.Contains(rel, "..") || strings.HasPrefix(rel, "/") {
			return fmt.Errorf("path %q", rel)
		}
		id, err := gitOut(checkout, "rev-parse", "HEAD:"+rel)
		if err != nil {
			return fmt.Errorf("%s: %w", rel, err)
		}
		if len(id) != 40 {
			return fmt.Errorf("%s: blob id", rel)
		}
		blobs[rel] = id
	}
	raw, err := json.MarshalIndent(struct {
		Commit string            `json:"commit"`
		Blobs  map[string]string `json:"blobs"`
	}{Commit: commit, Blobs: blobs}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return os.WriteFile(outPath, raw, 0o644)
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

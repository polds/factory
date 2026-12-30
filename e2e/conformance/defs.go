package conformance

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/polds/factory/internal/definition"
)

// rolePins is paths and git blob ids. It does not store file bodies.
type rolePins struct {
	Commit string            `json:"commit"`
	Blobs  map[string]string `json:"blobs"`
}

// ReadDefs prints the repo, ref prefix, pin, and issue key of two definition
// directories as KEY=VALUE lines. ROLE_BLOBS, when set, must match the pin
// files. A missing key fails closed.
func ReadDefs(primary, second string) error {
	left, leftPins, err := loadFactoryPins(primary)
	if err != nil {
		return err
	}
	right, rightPins, err := loadFactoryPins(second)
	if err != nil {
		return err
	}
	if err := matchRoleBlobs(os.Getenv("ROLE_BLOBS"), leftPins, rightPins); err != nil {
		return err
	}
	rows := [][2]string{
		{"PRIMARY_REPO", repoID(left)},
		{"PRIMARY_ROLE_REPO", roleSourceRepo(left)},
		{"PRIMARY_REF_PREFIX", left.Publish.RefPrefix},
		{"PRIMARY_PIN", leftPins.Commit},
		{"PRIMARY_ISSUE_KEY", left.Publish.IssueKey},
		{"SECOND_REPO", repoID(right)},
		{"SECOND_ROLE_REPO", roleSourceRepo(right)},
		{"SECOND_REF_PREFIX", right.Publish.RefPrefix},
		{"SECOND_PIN", rightPins.Commit},
		{"SECOND_ISSUE_KEY", right.Publish.IssueKey},
		{"FACTORY_PUBLISH_DRAFT_REPO", repoID(left)},
		{"FACTORY_ROLE_SOURCE_REPO", roleSourceRepo(left)},
		{"FACTORY_REF_PREFIX", left.Publish.RefPrefix},
		{"FACTORY_ISSUE_KEY", left.Publish.IssueKey},
		{"FACTORY_PRIMARY_NAME", left.Name},
		{"SECOND_NAME", right.Name},
		{"PRIMARY_CEILING_CENTS", strconv.FormatInt(left.Budget.CeilingCents, 10)},
		{"SECOND_CEILING_CENTS", strconv.FormatInt(right.Budget.CeilingCents, 10)},
		{"ROLE_PIN", leftPins.Commit},
		{"FACTORY_EVIDENCE_PACKAGE", strings.TrimPrefix(left.Evidence.Package, "./")},
		{"FACTORY_EVIDENCE_MUTATION", left.Evidence.Mutation},
		{"PRIMARY_EVIDENCE_PACKAGE", strings.TrimPrefix(left.Evidence.Package, "./")},
		{"PRIMARY_EVIDENCE_MUTATION", left.Evidence.Mutation},
		{"SECOND_EVIDENCE_PACKAGE", strings.TrimPrefix(right.Evidence.Package, "./")},
		{"SECOND_EVIDENCE_MUTATION", right.Evidence.Mutation},
	}
	for _, row := range rows {
		if row[1] == "" || strings.ContainsAny(row[1], "\n\r") {
			return fmt.Errorf("%s is empty", row[0])
		}
		if _, err := fmt.Printf("%s=%s\n", row[0], row[1]); err != nil {
			return err
		}
	}
	return nil
}

func loadFactoryPins(dir string) (definition.Factory, rolePins, error) {
	tree, diags := definition.LoadDir(dir)
	if tree == nil {
		return definition.Factory{}, rolePins{}, fmt.Errorf("definition %s", dir)
	}
	for _, diag := range diags {
		if diag.Severity == definition.SeverityError {
			return definition.Factory{}, rolePins{}, fmt.Errorf("%s: %s:%d: %s", dir, diag.File, diag.Line, diag.Message)
		}
	}
	factory := tree.Factory
	if factory.Publish == nil || factory.Publish.Repo == nil || factory.Publish.IssueKey == "" || factory.Publish.RefPrefix == "" {
		return definition.Factory{}, rolePins{}, fmt.Errorf("%s: publish repo, issue key, and ref prefix are required", dir)
	}
	if factory.Evidence == nil || strings.TrimSpace(factory.Evidence.Package) == "" || strings.TrimSpace(factory.Evidence.Mutation) == "" {
		return definition.Factory{}, rolePins{}, fmt.Errorf("%s: evidence package and mutation are required", dir)
	}
	if factory.RoleSource == nil || factory.RoleSource.Roster.Path == "" || factory.RoleSource.Seats.PathTemplate == "" || roleSourceRepo(factory) == "" {
		return definition.Factory{}, rolePins{}, fmt.Errorf("%s: role source paths are required", dir)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "role-pins.json"))
	if err != nil {
		return definition.Factory{}, rolePins{}, fmt.Errorf("%s: role pins: %w", dir, err)
	}
	var pins rolePins
	if err := json.Unmarshal(raw, &pins); err != nil {
		return definition.Factory{}, rolePins{}, fmt.Errorf("%s: role pins: %w", dir, err)
	}
	if len(pins.Commit) != 40 || len(pins.Blobs) == 0 {
		return definition.Factory{}, rolePins{}, fmt.Errorf("%s: role pins need a commit and blob ids", dir)
	}
	for path, id := range pins.Blobs {
		if path == "" || strings.Contains(path, "..") || len(id) != 40 {
			return definition.Factory{}, rolePins{}, fmt.Errorf("%s: bad pin %s", dir, path)
		}
		if strings.Contains(path, "\n") || looksLikeRoleBody(id) {
			return definition.Factory{}, rolePins{}, fmt.Errorf("%s: pin %s is not a blob id", dir, path)
		}
	}
	return factory, pins, nil
}

func matchRoleBlobs(raw string, primary, second rolePins) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("role_blobs is required")
	}
	var wrapped struct {
		Primary map[string]string `json:"primary"`
		Second  map[string]string `json:"second"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapped); err != nil {
		return fmt.Errorf("role_blobs is not JSON")
	}
	if wrapped.Primary == nil || wrapped.Second == nil {
		return fmt.Errorf("role_blobs must be {\"primary\":{...},\"second\":{...}}")
	}
	if !sameBlobs(wrapped.Primary, primary.Blobs) || !sameBlobs(wrapped.Second, second.Blobs) {
		return fmt.Errorf("role_blobs does not match the pin files")
	}
	return nil
}

// primaryBlobs accepts only the documented role_blobs object.
func primaryBlobs(raw string) (map[string]string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("role_blobs is required")
	}
	var wrapped struct {
		Primary map[string]string `json:"primary"`
		Second  map[string]string `json:"second"`
	}
	if err := json.Unmarshal([]byte(raw), &wrapped); err != nil {
		return nil, fmt.Errorf("role_blobs is not JSON")
	}
	if wrapped.Primary == nil || wrapped.Second == nil || len(wrapped.Primary) == 0 || len(wrapped.Second) == 0 {
		return nil, fmt.Errorf("role_blobs must be {\"primary\":{...},\"second\":{...}}")
	}
	return wrapped.Primary, nil
}

func sameBlobs(got, want map[string]string) bool {
	if len(got) != len(want) || len(want) == 0 {
		return false
	}
	for path, id := range want {
		if got[path] != id {
			return false
		}
	}
	return true
}

func roleSourceRepo(factory definition.Factory) string {
	if factory.RoleSource == nil || factory.RoleSource.Repo.Owner == "" || factory.RoleSource.Repo.Name == "" {
		return ""
	}
	return factory.RoleSource.Repo.Owner + "/" + factory.RoleSource.Repo.Name
}

func repoID(factory definition.Factory) string {
	if factory.Publish == nil || factory.Publish.Repo == nil {
		return ""
	}
	return factory.Publish.Repo.Owner + "/" + factory.Publish.Repo.Name
}

func looksLikeRoleBody(id string) bool {
	if len(id) != 40 {
		return true
	}
	_, err := hex.DecodeString(id)
	return err != nil
}

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const (
	// SourceGit is a git remote polled for that factory alone.
	SourceGit = "git"
	// SourcePath is a local directory. Dev and the chart bootstrap use it.
	// Kind api reuses SourceAPI ("api"), which is also a work-item source.
	SourcePath = "path"
)

// ErrSecondSource is returned when an apply names a source and the factory
// already has a different one. The applied tree is left in place.
var ErrSecondSource = errors.New("store: definition source is fixed")

// StaleGenerationError is returned when an API apply does not move the
// serving generation forward. Nothing is written.
type StaleGenerationError struct {
	Current int64
}

func (e *StaleGenerationError) Error() string {
	return "store: definition generation is not newer"
}

// DefinitionSource is the source record fixed at create.
// An empty GitURL is not a git source. Callers do not substitute another
// factory's remote or a later process-env value.
type DefinitionSource struct {
	Kind          string
	GitURL        string
	GitRef        string
	GitSubdir     string
	ProductionRef string
}

// GitSource is one git-backed factory. The poller uses these fields and
// does not consult the process environment.
type GitSource struct {
	FactoryID string
	Name      string
	Source    DefinitionSource
}

// SnapshotFile is one file of the applied tree.
type SnapshotFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// ErrAmbiguousFactory is returned when a key matches one factory's id and
// another factory's name. The read does not choose either row.
var ErrAmbiguousFactory = errors.New("store: factory reference is ambiguous")

// AppliedSnapshot is the definition a replica serves from the database.
type AppliedSnapshot struct {
	FactoryID    string
	Name         string
	DefinitionID string
	Source       DefinitionSource
	GitSHA       string
	Digest       string
	Generation   int64
	Files        []SnapshotFile
}

// AppliedIdentity is the current definition id and generation for one
// factory. It does not read the file body. A missing factory is ErrNotFound.
// A key that matches two rows is ErrAmbiguousFactory.
func (s *Store) AppliedIdentity(ctx context.Context, nameOrID string) (string, string, int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, COALESCE(f.current_definition_id, ''), COALESCE(d.generation, 0)
		FROM factories f
		LEFT JOIN definitions d ON d.id = f.current_definition_id
		WHERE f.id = $1 OR f.name = $1`, nameOrID)
	if err != nil {
		return "", "", 0, fmt.Errorf("store: definition identity: %w", err)
	}
	defer rows.Close()
	type identityRow struct {
		id, defID  string
		generation int64
	}
	var found []identityRow
	for rows.Next() {
		var row identityRow
		if err := rows.Scan(&row.id, &row.defID, &row.generation); err != nil {
			return "", "", 0, fmt.Errorf("store: definition identity: %w", err)
		}
		found = append(found, row)
	}
	if err := rows.Err(); err != nil {
		return "", "", 0, fmt.Errorf("store: definition identity: %w", err)
	}
	if len(found) == 0 {
		return "", "", 0, ErrNotFound
	}
	if len(found) > 1 {
		return "", "", 0, ErrAmbiguousFactory
	}
	return found[0].id, found[0].defID, found[0].generation, nil
}

// ReadAppliedSnapshot loads the applied tree and its source. A missing
// factory is ErrNotFound. A database error is returned as-is so the caller
// does not serve a memory copy.
func (s *Store) ReadAppliedSnapshot(ctx context.Context, nameOrID string) (AppliedSnapshot, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.name, COALESCE(f.current_definition_id, ''),
		       s.kind, s.git_url, s.git_ref, s.git_subdir, s.production_ref,
		       COALESCE(d.git_sha, ''), COALESCE(d.digest, ''), COALESCE(d.generation, 0),
		       COALESCE(d.files_json, '[]'::jsonb)
		FROM factories f
		LEFT JOIN factory_definition_sources s ON s.factory_id = f.id
		LEFT JOIN definitions d ON d.id = f.current_definition_id
		WHERE f.id = $1 OR f.name = $1`, nameOrID)
	if err != nil {
		return AppliedSnapshot{}, fmt.Errorf("store: read definition: %w", err)
	}
	defer rows.Close()
	var found []AppliedSnapshot
	for rows.Next() {
		var snap AppliedSnapshot
		var kind, url, ref, subdir, prod *string
		var files []byte
		if err := rows.Scan(
			&snap.FactoryID, &snap.Name, &snap.DefinitionID,
			&kind, &url, &ref, &subdir, &prod,
			&snap.GitSHA, &snap.Digest, &snap.Generation, &files,
		); err != nil {
			return AppliedSnapshot{}, fmt.Errorf("store: read definition: %w", err)
		}
		if kind != nil {
			snap.Source = DefinitionSource{
				Kind: *kind, GitURL: deref(url), GitRef: deref(ref),
				GitSubdir: deref(subdir), ProductionRef: deref(prod),
			}
		}
		if len(files) > 0 {
			if err := json.Unmarshal(files, &snap.Files); err != nil {
				return AppliedSnapshot{}, fmt.Errorf("store: read definition files: %w", err)
			}
		}
		if snap.Files == nil {
			snap.Files = []SnapshotFile{}
		}
		found = append(found, snap)
	}
	if err := rows.Err(); err != nil {
		return AppliedSnapshot{}, fmt.Errorf("store: read definition: %w", err)
	}
	if len(found) == 0 {
		return AppliedSnapshot{}, ErrNotFound
	}
	if len(found) > 1 {
		return AppliedSnapshot{}, ErrAmbiguousFactory
	}
	return found[0], nil
}

// ListGitSources returns every factory whose stored source is git.
// The process environment is not a row and is not included.
func (s *Store) ListGitSources(ctx context.Context) ([]GitSource, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT f.id, f.name, s.git_url, s.git_ref, s.git_subdir, s.production_ref
		FROM factory_definition_sources s
		JOIN factories f ON f.id = s.factory_id
		WHERE s.kind = 'git'
		ORDER BY f.name`)
	if err != nil {
		return nil, fmt.Errorf("store: list definition sources: %w", err)
	}
	defer rows.Close()
	var out []GitSource
	for rows.Next() {
		var row GitSource
		if err := rows.Scan(
			&row.FactoryID, &row.Name,
			&row.Source.GitURL, &row.Source.GitRef, &row.Source.GitSubdir, &row.Source.ProductionRef,
		); err != nil {
			return nil, fmt.Errorf("store: list definition sources: %w", err)
		}
		row.Source.Kind = SourceGit
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list definition sources: %w", err)
	}
	if out == nil {
		out = []GitSource{}
	}
	return out, nil
}

// bindDefinitionSource inserts the source on create and rejects a second
// source. DefaultSource is used only when the factory has no row. An
// existing row is returned unchanged, including when DefaultSource differs.
func bindDefinitionSource(ctx context.Context, tx pgx.Tx, factoryID string, d AppliedDefinition) (DefinitionSource, error) {
	var existing DefinitionSource
	err := tx.QueryRow(ctx, `
		SELECT kind, git_url, git_ref, git_subdir, production_ref
		FROM factory_definition_sources
		WHERE factory_id = $1
		FOR UPDATE`, factoryID).Scan(
		&existing.Kind, &existing.GitURL, &existing.GitRef, &existing.GitSubdir, &existing.ProductionRef,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		chosen, chooseErr := chooseNewSource(d)
		if chooseErr != nil {
			return DefinitionSource{}, chooseErr
		}
		if _, execErr := tx.Exec(ctx, `
			INSERT INTO factory_definition_sources (
			    factory_id, kind, git_url, git_ref, git_subdir, production_ref)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			factoryID, chosen.Kind, chosen.GitURL, chosen.GitRef, chosen.GitSubdir, chosen.ProductionRef,
		); execErr != nil {
			return DefinitionSource{}, fmt.Errorf("store: definition source: %w", execErr)
		}
		return chosen, nil
	}
	if err != nil {
		return DefinitionSource{}, fmt.Errorf("store: definition source: %w", err)
	}
	if d.Source != nil && !sameSource(existing, *d.Source) {
		return DefinitionSource{}, ErrSecondSource
	}
	return existing, nil
}

func chooseNewSource(d AppliedDefinition) (DefinitionSource, error) {
	switch {
	case d.Source != nil:
		return normalizeSource(*d.Source)
	case d.DefaultSource != nil:
		return normalizeSource(*d.DefaultSource)
	default:
		return DefinitionSource{Kind: SourcePath}, nil
	}
}

func normalizeSource(src DefinitionSource) (DefinitionSource, error) {
	src.Kind = strings.ToLower(strings.TrimSpace(src.Kind))
	src.GitURL = strings.TrimSpace(src.GitURL)
	src.GitRef = strings.TrimSpace(src.GitRef)
	src.GitSubdir = strings.TrimSpace(src.GitSubdir)
	src.ProductionRef = strings.TrimSpace(src.ProductionRef)
	switch src.Kind {
	case SourceGit:
		if src.GitURL == "" || src.GitRef == "" {
			return DefinitionSource{}, errors.New("store: git definition source requires url and ref")
		}
	case SourceAPI, SourcePath:
		src.GitURL = ""
		src.GitRef = ""
		src.GitSubdir = ""
		src.ProductionRef = ""
	default:
		return DefinitionSource{}, errors.New("store: definition source is invalid")
	}
	return src, nil
}

func sameSource(a, b DefinitionSource) bool {
	na, aerr := normalizeSource(a)
	nb, berr := normalizeSource(b)
	if aerr != nil || berr != nil {
		return false
	}
	return na == nb
}

func columnSource(kind string) string {
	switch kind {
	case SourceGit:
		return SourceGit
	case SourceAPI:
		return SourceAPI
	case SourcePath:
		return "local"
	default:
		return "local"
	}
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

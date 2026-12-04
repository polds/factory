package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/store"
)

// applyOptions is the per-apply source and generation. It is not read from
// the process environment at poll or serve time.
type applyOptions struct {
	explicit        *store.DefinitionSource
	gitSHA          string
	generation      int64
	checkGeneration bool
}

type applyOptionsKey struct{}

func withApplyOptions(ctx context.Context, opt applyOptions) context.Context {
	return context.WithValue(ctx, applyOptionsKey{}, opt)
}

func applyOptionsFrom(ctx context.Context) applyOptions {
	opt, _ := ctx.Value(applyOptionsKey{}).(applyOptions)
	return opt
}

// processSource is the deployment default copied onto a factory that omits
// a source, at apply only. Pollers and GET do not call it.
func (s *Server) processSource() store.DefinitionSource {
	if url := strings.TrimSpace(s.cfg.DefinitionGitURL); url != "" {
		ref := strings.TrimSpace(s.cfg.DefinitionGitRef)
		if ref == "" {
			ref = "main"
		}
		return store.DefinitionSource{
			Kind:          store.SourceGit,
			GitURL:        url,
			GitRef:        ref,
			GitSubdir:     strings.TrimSpace(s.cfg.DefinitionGitSubdir),
			ProductionRef: strings.TrimSpace(s.cfg.DefinitionGitProductionRef),
		}
	}
	if strings.EqualFold(strings.TrimSpace(s.cfg.DefinitionSource), store.SourceAPI) {
		return store.DefinitionSource{Kind: store.SourceAPI}
	}
	return store.DefinitionSource{Kind: store.SourcePath}
}

// rejectsAPIPush reports whether PUT /definition must 409 for this factory.
// A stored source wins over the process default. A missing factory uses the
// default that would be copied at create. A database error refuses the write.
func (s *Server) rejectsAPIPush(ctx context.Context, name string) (bool, error) {
	snap, err := s.store.ReadAppliedSnapshot(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return s.processSource().Kind != store.SourceAPI, nil
	}
	if err != nil {
		return true, err
	}
	if snap.Source.Kind == "" {
		return true, errors.New("server: definition source is missing")
	}
	return snap.Source.Kind != store.SourceAPI, nil
}

func (s *Server) publishedGeneration(ctx context.Context, name string) (int64, error) {
	snap, err := s.store.ReadAppliedSnapshot(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return snap.Generation, nil
}

func (s *Server) definitionView(snap store.AppliedSnapshot) (api.DefinitionView, error) {
	view := api.DefinitionView{Files: make([]api.DefinitionFile, 0, len(snap.Files))}
	for _, file := range snap.Files {
		view.Files = append(view.Files, api.DefinitionFile{Path: file.Path, Content: file.Content})
	}
	switch snap.Source.Kind {
	case store.SourceGit:
		view.Source = api.DefinitionGit
		view.Editable = false
		view.ProductionRef = snap.Source.ProductionRef
		view.GitSHA = snap.GitSHA
		view.ForgeURL = forgeTreeURL(snap.Source.GitURL, snap.GitSHA, snap.Source.GitSubdir)
	case store.SourceAPI:
		view.Source = api.DefinitionSourceAPI
		view.Editable = false
	case store.SourcePath:
		view.Source = api.DefinitionLocal
		view.Editable = true
	default:
		return api.DefinitionView{}, fmt.Errorf("server: definition source %q is not stored", snap.Source.Kind)
	}
	return view, nil
}

// hydrate loads the applied tree from the database into this process.
// It does not write a new definition row and does not read the process
// environment. A database error fails the boot.
func (s *Server) hydrate(ctx context.Context, snap store.AppliedSnapshot) error {
	if snap.Source.Kind == "" {
		return errors.New("server: definition source is missing")
	}
	if len(snap.Files) == 0 {
		return nil
	}
	parent := filepath.Dir(s.cfg.DefinitionPath)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(parent, ".hydrate-*")
	if err != nil {
		return err
	}
	files := make([]api.DefinitionFile, 0, len(snap.Files))
	for _, file := range snap.Files {
		files = append(files, api.DefinitionFile{Path: file.Path, Content: file.Content})
	}
	if err := materializeDefinition(dir, files); err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	tree, diags, loadErr := loadTree(dir)
	if loadErr != nil || tree == nil || len(errorTexts(diags)) > 0 {
		_ = os.RemoveAll(dir)
		if loadErr != nil {
			return loadErr
		}
		return fmt.Errorf("%w: stored definition is invalid", errDefinitionRejected)
	}
	fac, err := s.store.GetFactory(ctx, snap.FactoryID)
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	return s.rememberLoaded(ctx, tree, fac, dir)
}

func (s *Server) rememberLoaded(ctx context.Context, tree *definition.Tree, fac store.Factory, dir string) error {
	agents, err := s.store.ListAgents(ctx, fac.ID)
	if err != nil {
		return err
	}
	next := loaded{
		tree:    tree,
		factory: fac,
		byName:  make(map[string]string, len(agents)),
		byID:    make(map[string]boundAgent, len(agents)),
		dir:     dir,
	}
	for _, agent := range agents {
		spec, ok := tree.Agents[agent.Name]
		if !ok {
			continue
		}
		next.byName[agent.Name] = agent.ID
		next.byID[agent.ID] = boundAgent{name: agent.Name, agent: spec, runner: tree.Runners[spec.Runner]}
	}
	s.mu.Lock()
	prev := s.loaded.dir
	if s.loadedBy == nil {
		s.loadedBy = map[string]loaded{}
	}
	s.loadedBy[fac.ID] = next
	// The default snapshot follows the apply so a single-factory process
	// still sees the tree it just published. Other factories stay in loadedBy.
	s.loaded = next
	used := false
	for _, row := range s.loadedBy {
		if row.dir == prev {
			used = true
			break
		}
	}
	s.mu.Unlock()
	if !used && prev != "" && prev != dir && prev != s.cfg.DefinitionPath {
		_ = os.RemoveAll(prev)
	}
	return nil
}

// snapshotFor returns the applied tree for one factory. It does not fall
// back to another factory's tree.
func (s *Server) snapshotFor(factoryID string) loaded {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loadedBy != nil {
		if row, ok := s.loadedBy[factoryID]; ok {
			return row
		}
	}
	if s.loaded.factory.ID == factoryID || s.loaded.factory.Name == factoryID {
		return s.loaded
	}
	// Unit tests set one tree and leave its factory id empty. A populated
	// loadedBy means this id is a different factory, so it gets no tree.
	if len(s.loadedBy) == 0 && s.loaded.tree != nil && s.loaded.factory.ID == "" {
		return s.loaded
	}
	return loaded{}
}

func snapshotFilesJSON(dir string) (json.RawMessage, error) {
	files, err := definitionFiles(dir)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("server: definition tree has no files")
	}
	raw, err := json.Marshal(files)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func parseExplicitSource(raw *uploadedSource) (*store.DefinitionSource, error) {
	if raw == nil {
		return nil, nil
	}
	src := store.DefinitionSource{
		Kind:          strings.ToLower(strings.TrimSpace(raw.Kind)),
		GitURL:        strings.TrimSpace(raw.URL),
		GitRef:        strings.TrimSpace(raw.Ref),
		GitSubdir:     strings.TrimSpace(raw.Subdir),
		ProductionRef: strings.TrimSpace(raw.ProductionRef),
	}
	switch src.Kind {
	case store.SourceGit:
		if src.GitURL == "" || src.GitRef == "" {
			return nil, api.ErrDefinitionSourceInvalid
		}
	case store.SourceAPI, store.SourcePath:
	default:
		return nil, api.ErrDefinitionSourceInvalid
	}
	return &src, nil
}

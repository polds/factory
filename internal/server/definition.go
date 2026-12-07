package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/harness"
	"github.com/polds/factory/internal/store"
)

type boundAgent struct {
	name   string
	agent  definition.Agent
	runner definition.Runner
}

type loaded struct {
	tree    *definition.Tree
	factory store.Factory
	byName  map[string]string
	byID    map[string]boundAgent
	// dir is the tree on disk. Boot, git-sync, and a successful upload all
	// use DefinitionPath. A failed upload may still reference its temp dir.
	dir string
}

func (s *Server) applyBoot(ctx context.Context) error {
	if err := s.restoreBootstrapGrant(ctx); err != nil {
		return err
	}
	name := factoryDeclaredName(s.cfg.DefinitionPath)
	if name != "" {
		snap, err := s.store.ReadAppliedSnapshot(ctx, name)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		// Git and API factories are served from the database. Re-applying
		// this pod's disk would hide a tree another replica already applied.
		// A path source is the chart directory, so boot still publishes it.
		if err == nil && snap.Source.Kind != store.SourcePath && snap.Source.Kind != "" {
			return s.hydrate(ctx, snap)
		}
	}
	if name == "" {
		// An empty directory is not a definition. API mode waits for PUT.
		// A second replica of a git or path install serves the rows that
		// are already in the database and does not publish the empty dir.
		if s.processSource().Kind == store.SourceAPI {
			return nil
		}
		factories, err := s.store.ListFactories(ctx)
		if err != nil {
			return err
		}
		if len(factories) > 0 {
			return nil
		}
	}
	if err := s.publishDirectory(ctx, s.cfg.DefinitionPath); err != nil {
		return err
	}
	return nil
}

func loadTree(path string) (*definition.Tree, []definition.Diagnostic, error) {
	tree, diags := definition.LoadDir(path)
	if tree == nil {
		if len(diags) == 0 {
			return nil, nil, fmt.Errorf("server: definition %s: unreadable", path)
		}
		return nil, diags, fmt.Errorf("server: definition: %s", strings.Join(errorTexts(diags), "; "))
	}
	return tree, diags, nil
}

func (s *Server) applyTree(ctx context.Context, tree *definition.Tree) (string, error) {
	return s.applyTreeDir(ctx, tree, s.cfg.DefinitionPath)
}

func (s *Server) applyTreeDir(ctx context.Context, tree *definition.Tree, dir string) (string, error) {
	if err := s.applyDefaultRates(tree); err != nil {
		return "", err
	}
	prev := s.snapshot()
	applied, err := s.appliedDefinition(tree)
	if err != nil {
		return "", err
	}
	opt := applyOptionsFrom(ctx)
	applied.Source = opt.explicit
	def := s.processSource()
	applied.DefaultSource = &def
	applied.Digest = tree.Digest
	applied.Generation = opt.generation
	applied.CheckGeneration = opt.checkGeneration
	existing, readErr := s.store.ReadAppliedSnapshot(ctx, tree.Factory.Name)
	if readErr != nil && !errors.Is(readErr, store.ErrNotFound) {
		return "", readErr
	}
	if opt.gitSHA != "" {
		applied.GitSHA = opt.gitSHA
	} else if readErr == nil {
		applied.GitSHA = existing.GitSHA
	}
	if !opt.checkGeneration && readErr == nil {
		applied.Generation = existing.Generation
	}
	files, err := snapshotFilesJSON(dir)
	if err != nil {
		return "", err
	}
	applied.FilesJSON = files
	applied.SingleFactory = s.patMode()
	_, lookupErr := s.store.GetFactory(ctx, tree.Factory.Name)
	created := errors.Is(lookupErr, store.ErrNotFound)
	if lookupErr != nil && !created {
		return "", lookupErr
	}
	id, err := s.store.ApplyDefinition(ctx, tree.Factory.Name, applied)
	if errors.Is(err, store.ErrSecondFactory) {
		return "", errors.New("server: FACTORY_GITHUB_TOKEN_MODE=pat refuses a second factory")
	}
	if errors.Is(err, store.ErrSecondSource) {
		return "", api.ErrSecondDefinitionSource
	}
	var stale *store.StaleGenerationError
	if errors.As(err, &stale) {
		return "", err
	}
	if err != nil {
		return "", err
	}
	fac, err := s.store.GetFactory(ctx, tree.Factory.Name)
	if err != nil {
		return "", err
	}
	if s.afterApplyBeforeSeed != nil {
		s.afterApplyBeforeSeed()
	}
	if err := s.rememberLoaded(ctx, tree, fac, dir, id, applied.Generation); err != nil {
		return "", err
	}
	if prev.dir != "" && prev.dir != dir && prev.dir != s.cfg.DefinitionPath && s.snapshot().dir == dir {
		_ = os.RemoveAll(prev.dir)
	}
	s.pokeDef()
	// Schedules and webhook registrations follow the published tree, before
	// the dispatcher claims a delivery that names an agent.
	if err := s.syncDefinition(ctx, tree); err != nil {
		return "", err
	}
	if err := s.syncFactoryScope(ctx, fac.ID, tree, dir, created); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Server) patMode() bool {
	mode := strings.ToLower(strings.TrimSpace(s.cfg.GitHubTokenMode))
	return mode == "" || mode == "pat"
}

func (s *Server) applyDefaultRates(tree *definition.Tree) error {
	if tree == nil || strings.TrimSpace(s.cfg.DefaultRates) == "" {
		return nil
	}
	if tree.Factory.Inference != nil && tree.Factory.Inference.Rates != nil {
		return nil
	}
	parsed, err := harness.ParseSpendPrice(s.cfg.DefaultRates)
	if err != nil {
		return err
	}
	if _, ok := parsed.WorstCaseCents(); !ok {
		return errors.New("inference rates are not priced")
	}
	rates := &definition.InferenceRates{
		PromptByteCap: parsed.PromptByteCap,
		MaxTokens:     parsed.MaxTokens,
	}
	for _, model := range parsed.Models {
		rates.Models = append(rates.Models, definition.ModelRate{
			Name: model.Name, InputCostPerToken: model.InputCostPerToken,
			OutputCostPerToken:          model.OutputCostPerToken,
			CacheCreationInputTokenCost: model.CacheCreationInputTokenCost,
			InputAbove:                  model.InputAbove, OutputAbove: model.OutputAbove,
		})
	}
	if tree.Factory.Inference == nil {
		tree.Factory.Inference = &definition.Inference{}
	}
	tree.Factory.Inference.Rates = rates
	return nil
}

func (s *Server) syncFactoryScope(ctx context.Context, factoryID string, tree *definition.Tree, dir string, created bool) error {
	if s.store == nil || tree == nil {
		return nil
	}
	if tree.Factory.Budget != nil && tree.Factory.Budget.CeilingCents > 0 {
		if err := s.store.UpsertFactoryBudget(ctx, factoryID, "", tree.Factory.Budget.CeilingCents); err != nil {
			return err
		}
	}
	for _, repo := range tree.Factory.Repositories {
		if repo.CeilingCents <= 0 || repo.Owner == "" || repo.Name == "" {
			continue
		}
		if err := s.store.UpsertFactoryBudget(ctx, factoryID, repo.Owner+"/"+repo.Name, repo.CeilingCents); err != nil {
			return err
		}
	}
	if _, _, err := s.store.EnsureFactoryKey(ctx, factoryID); err != nil {
		return err
	}
	return s.bindBootstrapSecrets(ctx, factoryID, tree.Factory.Name, created)
}

// bootstrapName is the factory that receives FACTORY_BOOTSTRAP_SECRET_*.
// FACTORY_BOOTSTRAP_FACTORY wins. Otherwise the name is the boot definition's
// factory.yaml name, read once from DefinitionPath.
func (s *Server) bootstrapName() string {
	if name := strings.TrimSpace(s.cfg.BootstrapFactory); name != "" {
		return name
	}
	s.mu.Lock()
	name, read := s.bootDefinitionName, s.bootDefinitionRead
	s.mu.Unlock()
	if read {
		return name
	}
	name = factoryDeclaredName(s.cfg.DefinitionPath)
	s.mu.Lock()
	if !s.bootDefinitionRead {
		s.bootDefinitionName = name
		s.bootDefinitionRead = true
	} else {
		name = s.bootDefinitionName
	}
	s.mu.Unlock()
	return name
}

func factoryDeclaredName(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	tree, _ := definition.LoadDir(dir)
	if tree == nil {
		return ""
	}
	return strings.TrimSpace(tree.Factory.Name)
}

// bindBootstrapSecrets copies FACTORY_BOOTSTRAP_SECRET_* onto the factory id
// recorded in bootstrap_grant. That row has no foreign key, so deleting the
// factory does not clear it, and a later factory is never claimed. A restart
// copies the grant back only when that id still exists. With no store, tests
// bind the named create in memory.
func (s *Server) bindBootstrapSecrets(ctx context.Context, factoryID, declaredName string, created bool) error {
	if factoryID == "" || len(s.cfg.BootstrapSecrets) == 0 {
		return nil
	}
	if s.db == nil {
		s.bindBootstrapMemory(factoryID, declaredName, created)
		return nil
	}
	stored, err := s.bootstrapGrantID(ctx)
	if err != nil {
		return err
	}
	if stored != "" {
		if stored == factoryID {
			s.copyBootstrap(stored)
		}
		return nil
	}
	if !created || strings.TrimSpace(declaredName) != s.bootstrapName() || s.bootstrapName() == "" {
		return nil
	}
	claimed, err := s.claimBootstrapGrant(ctx, factoryID)
	if err != nil {
		return err
	}
	if claimed {
		s.copyBootstrap(factoryID)
	}
	return nil
}

func (s *Server) restoreBootstrapGrant(ctx context.Context) error {
	if s.db == nil || len(s.cfg.BootstrapSecrets) == 0 {
		return nil
	}
	id, err := s.bootstrapGrantID(ctx)
	if err != nil || id == "" {
		return err
	}
	var n int
	if err := s.db.QueryRow(ctx, `SELECT count(*) FROM factories WHERE id = $1`, id).Scan(&n); err != nil {
		return err
	}
	if n != 1 {
		return nil
	}
	s.copyBootstrap(id)
	return nil
}

func (s *Server) bootstrapGrantID(ctx context.Context) (string, error) {
	var id string
	err := s.db.QueryRow(ctx, `SELECT factory_id FROM bootstrap_grant`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return id, nil
}

func (s *Server) claimBootstrapGrant(ctx context.Context, factoryID string) (bool, error) {
	tag, err := s.db.Exec(ctx, `
		INSERT INTO bootstrap_grant (singleton, factory_id)
		SELECT TRUE, $1
		WHERE NOT EXISTS (SELECT 1 FROM bootstrap_grant)`, factoryID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *Server) bindBootstrapMemory(factoryID, declaredName string, created bool) {
	if !created || strings.TrimSpace(declaredName) != s.bootstrapName() || s.bootstrapName() == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bootstrapFactoryID != "" && s.bootstrapFactoryID != factoryID {
		return
	}
	s.bootstrapFactoryID = factoryID
	s.copyBootstrapLocked(factoryID)
}

func (s *Server) copyBootstrap(factoryID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bootstrapFactoryID = factoryID
	s.copyBootstrapLocked(factoryID)
}

func (s *Server) copyBootstrapLocked(factoryID string) {
	next := map[string]map[string]string{}
	for id, grants := range s.cfg.FactorySecrets {
		copied := make(map[string]string, len(grants))
		for name, value := range grants {
			copied[name] = value
		}
		next[id] = copied
	}
	grants := next[factoryID]
	if grants == nil {
		grants = map[string]string{}
		next[factoryID] = grants
	}
	for name, value := range s.cfg.BootstrapSecrets {
		if _, exists := grants[name]; !exists {
			grants[name] = value
		}
	}
	s.cfg.FactorySecrets = next
}

func (s *Server) snapshot() loaded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loaded
}

func (s *Server) appliedDefinition(tree *definition.Tree) (store.AppliedDefinition, error) {
	var rates any
	if tree.Factory.Inference != nil {
		rates = tree.Factory.Inference.Rates
	}
	spec, err := json.Marshal(map[string]any{
		"name":         tree.Factory.Name,
		"secrets":      tree.Factory.Secrets,
		"digest":       tree.Digest,
		"repositories": tree.Factory.Repositories,
		"publish":      tree.Factory.Publish,
		"evidence":     tree.Factory.Evidence,
		"budget":       tree.Factory.Budget,
		"rates":        rates,
	})
	if err != nil {
		return store.AppliedDefinition{}, err
	}
	names := make([]string, 0, len(tree.Runners))
	for name := range tree.Runners {
		names = append(names, name)
	}
	sort.Strings(names)
	runners := make([]store.DefinedRunner, 0, len(names))
	for _, name := range names {
		runner := tree.Runners[name]
		platform, err := json.Marshal(map[string]any{
			"os":          runner.OS,
			"arch":        runner.Arch,
			"dockerImage": runner.DockerImage,
		})
		if err != nil {
			return store.AppliedDefinition{}, err
		}
		shape, err := json.Marshal(map[string]any{
			"vcpus":    runner.VCPUs,
			"memoryGb": runner.MemoryGB,
		})
		if err != nil {
			return store.AppliedDefinition{}, err
		}
		setup := runner.SetupCommands
		if setup == nil {
			setup = []string{}
		}
		setupJSON, err := json.Marshal(setup)
		if err != nil {
			return store.AppliedDefinition{}, err
		}
		runners = append(runners, store.DefinedRunner{
			Name:              name,
			PlatformJSON:      platform,
			InstanceShapeJSON: shape,
			SetupCommands:     setupJSON,
		})
	}
	agentNames := make([]string, 0, len(tree.Agents))
	for name := range tree.Agents {
		agentNames = append(agentNames, name)
	}
	sort.Strings(agentNames)
	agents := make([]store.DefinedAgent, 0, len(agentNames))
	for _, name := range agentNames {
		agent := tree.Agents[name]
		agentSpec, err := json.Marshal(map[string]any{
			"model":    agent.Model,
			"runner":   agent.Runner,
			"pool":     agent.Pool,
			"secrets":  agent.Secrets,
			"maxTurns": agent.MaxTurns,
		})
		if err != nil {
			return store.AppliedDefinition{}, err
		}
		agents = append(agents, store.DefinedAgent{
			Name:      name,
			AgentType: agent.AgentType,
			Runner:    agent.Runner,
			SpecJSON:  agentSpec,
		})
	}
	autoNames := make([]string, 0, len(tree.Automations))
	for name := range tree.Automations {
		autoNames = append(autoNames, name)
	}
	sort.Strings(autoNames)
	automations := make([]store.DefinedAutomation, 0, len(autoNames))
	for _, name := range autoNames {
		auto := tree.Automations[name]
		triggers, err := json.Marshal(auto.Triggers)
		if err != nil {
			return store.AppliedDefinition{}, err
		}
		if auto.Triggers == nil {
			triggers = []byte(`[]`)
		}
		overrides, err := automationOverrides(auto)
		if err != nil {
			return store.AppliedDefinition{}, err
		}
		automations = append(automations, store.DefinedAutomation{
			Name:          name,
			Enabled:       auto.Enabled,
			TriggersJSON:  triggers,
			Prompt:        auto.Body,
			OverridesJSON: overrides,
		})
	}
	return store.AppliedDefinition{
		SchemaVersion:    tree.Factory.SchemaVersion,
		Alias:            tree.Factory.Alias,
		DefinitionSource: api.DefinitionLocal,
		SpecJSON:         spec,
		Agents:           agents,
		Runners:          runners,
		Automations:      automations,
	}, nil
}

// automationOverrides is the execution settings stored on
// automations.overrides_json. Secrets are names. Values are not on the
// definition type and are not written here.
func automationOverrides(auto definition.Automation) (json.RawMessage, error) {
	raw, err := json.Marshal(struct {
		Model              string   `json:"model,omitempty"`
		Runner             string   `json:"runner,omitempty"`
		Pool               string   `json:"pool,omitempty"`
		Secrets            []string `json:"secrets,omitempty"`
		IdleTimeoutMinutes int      `json:"idleTimeoutMinutes,omitempty"`
	}{
		Model:              auto.Model,
		Runner:             auto.Runner,
		Pool:               auto.Pool,
		Secrets:            auto.Secrets,
		IdleTimeoutMinutes: auto.IdleTimeoutMinutes,
	})
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func errorTexts(diags []definition.Diagnostic) []string {
	var out []string
	for _, diag := range diags {
		if diag.Severity != definition.SeverityError {
			continue
		}
		out = append(out, fmt.Sprintf("%s:%d: %s", diag.File, diag.Line, diag.Message))
	}
	return out
}

func toDiagnostics(diags []definition.Diagnostic) []api.Diagnostic {
	out := make([]api.Diagnostic, 0, len(diags))
	for _, diag := range diags {
		out = append(out, api.Diagnostic{File: diag.File, Line: diag.Line, Severity: diag.Severity, Message: diag.Message})
	}
	return out
}

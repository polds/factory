package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/handoff"
	"github.com/polds/factory/internal/store"
)

func (s *Server) ListFactories(ctx context.Context) ([]api.Factory, error) {
	rows, err := s.store.ListFactories(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Factory, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAPIFactory(row))
	}
	return out, nil
}

func (s *Server) GetFactory(ctx context.Context, id string) (api.Factory, error) {
	fac, err := s.factory(ctx, id)
	if err != nil {
		return api.Factory{}, err
	}
	return toAPIFactory(fac), nil
}

// FactoryBudget returns the factory-wide ceiling row. A missing factory or
// a factory with no budget row is api.ErrNotFound. The read does not invent
// a ceiling from the definition.
func (s *Server) FactoryBudget(ctx context.Context, nameOrID string) (api.FactoryBudget, error) {
	fac, err := s.factory(ctx, nameOrID)
	if err != nil {
		return api.FactoryBudget{}, err
	}
	row, err := s.store.FactoryBudget(ctx, fac.ID, "")
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return api.FactoryBudget{}, api.ErrNotFound
		}
		return api.FactoryBudget{}, err
	}
	return api.FactoryBudget{
		CeilingCents:  row.CeilingCents,
		SpentCents:    row.SpentCents,
		ReservedCents: row.ReservedCents,
	}, nil
}

func (s *Server) ApplyDefinition(ctx context.Context, factoryID string) (api.DefinitionRef, []api.Diagnostic, error) {
	fac, err := s.factory(ctx, factoryID)
	if err != nil {
		return api.DefinitionRef{}, nil, err
	}
	tree, diags, err := loadTree(s.cfg.DefinitionPath)
	if tree == nil {
		if len(diags) > 0 {
			return api.DefinitionRef{}, toDiagnostics(diags), nil
		}
		return api.DefinitionRef{}, nil, err
	}
	if len(errorTexts(diags)) > 0 {
		return api.DefinitionRef{}, toDiagnostics(diags), nil
	}
	if tree.Factory.Name != fac.Name {
		return api.DefinitionRef{}, []api.Diagnostic{{
			File:     "factory.yaml",
			Line:     1,
			Severity: definition.SeverityError,
			Message:  "definition name does not match factory",
		}}, nil
	}
	id, err := s.applyTree(ctx, tree)
	if err != nil {
		return api.DefinitionRef{}, toDiagnostics(diags), err
	}
	return api.DefinitionRef{ID: id}, toDiagnostics(diags), nil
}

func (s *Server) ListAgents(ctx context.Context, factoryID string) ([]api.Agent, error) {
	fac, err := s.factory(ctx, factoryID)
	if err != nil {
		return nil, err
	}
	rows, err := s.store.ListAgents(ctx, fac.ID)
	if err != nil {
		return nil, err
	}
	out := make([]api.Agent, 0, len(rows))
	for _, row := range rows {
		out = append(out, toAPIAgent(row))
	}
	return out, nil
}

func (s *Server) StartRun(ctx context.Context, req api.RunRequest) (api.Run, error) {
	fac, err := s.factory(ctx, req.Factory)
	if err != nil {
		return api.Run{}, err
	}
	snap := s.snapshot()
	agentID, bound, err := s.resolveAgent(req.Agent, fac.ID, snap)
	if err != nil {
		return api.Run{}, err
	}
	priority, err := parsePriority(req.Priority)
	if err != nil {
		return api.Run{}, err
	}
	pool := bound.agent.Pool
	if pool == "" {
		pool = s.cfg.WorkerPool
	}
	// The stored prompt is what the model receives. A direct run previously
	// kept only req.Prompt, so the agent body never left factoryd.
	prompt := handoff.DirectPrompt(bound.agent, req.Prompt, s.redactEnv())
	run, err := s.store.CreateRun(ctx, store.NewRun{
		FactoryID: fac.ID,
		AgentID:   agentID,
		Pool:      pool,
		Priority:  priority,
		Prompt:    prompt,
		Title:     req.Title,
		Repo:      req.Repo,
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return api.Run{}, api.ErrNotFound
		}
		return api.Run{}, err
	}
	s.nudge()
	return toAPIRun(s.withSource(ctx, run), s.snapshot()), nil
}

func (s *Server) GetRun(ctx context.Context, id string) (api.Run, error) {
	run, err := s.store.GetRun(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return api.Run{}, api.ErrNotFound
		}
		return api.Run{}, err
	}
	return toAPIRun(s.withSource(ctx, run), s.snapshot()), nil
}

func (s *Server) ListRuns(ctx context.Context, f api.RunFilter) ([]api.Run, error) {
	rows, err := s.selectRuns(ctx, f)
	if err != nil {
		return nil, err
	}
	snap := s.snapshot()
	out := make([]api.Run, 0, len(rows))
	for _, run := range rows {
		out = append(out, toAPIRun(run, snap))
	}
	return out, nil
}

func (s *Server) CancelRun(ctx context.Context, id string) (api.Run, error) {
	run, err := s.cancelRun(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return api.Run{}, api.ErrNotFound
		}
		if errors.Is(err, store.ErrAlreadyTerminal) {
			return api.Run{}, api.ErrConflict
		}
		return api.Run{}, err
	}
	if isTerminalStatus(run.Status) {
		s.settleCancel(ctx, id)
		return toAPIRun(s.withSource(ctx, run), s.snapshot()), nil
	}
	workerID := run.WorkerID
	if workerID == "" {
		workerID = s.workerForRun(id)
	}
	if workerID != "" {
		if err := s.gw.Cancel(ctx, workerID, id); err != nil {
			s.log.Error("cancel", "run_id", id, "err", err)
		}
	}
	s.armGrace(id)
	return toAPIRun(s.withSource(ctx, run), s.snapshot()), nil
}

func (s *Server) IngestEvents(ctx context.Context, runID, bearer string, startIdx int, lines [][]byte) error {
	execID, ok, err := s.matchToken(ctx, runID, tokenHash(bearer))
	if err != nil {
		return err
	}
	if !ok {
		return api.ErrUnauthorized
	}
	if len(lines) == 0 {
		return nil
	}
	evs := make([]json.RawMessage, 0, len(lines))
	for _, line := range lines {
		if !json.Valid(line) {
			return errors.New("server: event is not json")
		}
		evs = append(evs, json.RawMessage(append([]byte(nil), line...)))
	}
	if _, err := s.store.AppendEvents(ctx, runID, execID, startIdx, evs); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return api.ErrUnauthorized
		}
		return err
	}
	s.hub.Publish(runID)
	if sawQuestion(lines) {
		s.onQuestion(ctx, runID)
		s.noteQuestion(ctx, runID, lines)
	}
	s.noteIngest(ctx, runID, lines)
	s.reclassifyAfterHarness(ctx, runID, lines)
	return nil
}

func (s *Server) factory(ctx context.Context, nameOrID string) (store.Factory, error) {
	fac, err := s.store.GetFactory(ctx, nameOrID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Factory{}, api.ErrNotFound
		}
		return store.Factory{}, err
	}
	return fac, nil
}

func (s *Server) resolveAgent(name, factoryID string, snap loaded) (string, boundAgent, error) {
	if snap.factory.ID != factoryID && snap.factory.Name != factoryID {
		return "", boundAgent{}, api.ErrNotFound
	}
	if name == "" {
		if len(snap.byName) != 1 {
			return "", boundAgent{}, fmt.Errorf("server: agent is required")
		}
		for _, id := range snap.byName {
			return id, snap.byID[id], nil
		}
		return "", boundAgent{}, fmt.Errorf("server: agent is required")
	}
	id, ok := snap.byName[name]
	if !ok {
		return "", boundAgent{}, api.ErrNotFound
	}
	bound, ok := snap.byID[id]
	if !ok {
		return "", boundAgent{}, api.ErrNotFound
	}
	return id, bound, nil
}

func parsePriority(name string) (store.Priority, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "interactive":
		return store.PriorityInteractive, nil
	case "pipeline":
		return store.PriorityPipeline, nil
	case "batch":
		return store.PriorityBatch, nil
	default:
		return 0, fmt.Errorf("server: priority %q", name)
	}
}

func priorityName(p store.Priority) string {
	switch p {
	case store.PriorityBatch:
		return "batch"
	case store.PriorityPipeline:
		return "pipeline"
	case store.PriorityInteractive:
		return "interactive"
	default:
		return ""
	}
}

func toAPIFactory(f store.Factory) api.Factory {
	return api.Factory{ID: f.ID, Name: f.Name, Alias: f.Alias}
}

func toAPIAgent(a store.Agent) api.Agent {
	return api.Agent{ID: a.ID, Name: a.Name, FactoryID: a.FactoryID}
}

func toAPIRun(run store.Run, snap loaded) api.Run {
	agent := ""
	if bound, ok := snap.byID[run.AgentID]; ok {
		agent = bound.name
	}
	return api.Run{
		ID:             run.ID,
		Status:         run.Status,
		FactoryID:      run.FactoryID,
		Agent:          agent,
		Title:          run.Title,
		Priority:       priorityName(run.Priority),
		Repo:           run.Repo,
		WorkItemID:     run.WorkItemID,
		ParentRunID:    run.ParentRunID,
		ConversationID: run.ConversationID,
		Stage:          run.Stage,
		ModelID:        run.ModelID,
		FailureReason:  run.FailureReason,
		CreatedAt:      run.CreatedAt.UTC(),
		StartedAt:      utcPtr(run.StartedAt),
		Worker:         run.WorkerID,
		Source:         run.Source,
	}
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

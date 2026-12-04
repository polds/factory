package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/harness"
	"github.com/polds/factory/internal/inference"
	"github.com/polds/factory/internal/protocol"
	"github.com/polds/factory/internal/store"
)

const (
	defaultDockerImage  = "factory-m1-task:dev"
	defaultSidecarImage = "factory-harness:dev"
	defaultMaxTurns     = 40

	// Same identity the M2 live agent used once it configured git itself.
	defaultGitName  = "Agent"
	defaultGitEmail = "agent@example.com"
)

func (s *Server) taskEnv(ctx context.Context, run store.Run, bound boundAgent) (map[string]string, error) {
	prepared, prepErr := s.prepareMeasure(ctx, run, bound)
	if prepErr != nil {
		return nil, prepErr
	}
	bound = prepared.bound
	factorySecrets := []string(nil)
	snap, snapErr := s.snapshotFor(ctx, run.FactoryID)
	if snapErr != nil {
		return nil, snapErr
	}
	if snap.tree != nil {
		factorySecrets = snap.tree.Factory.Secrets
	}
	agentSecrets := bound.agent.Secrets
	if auto, ok := s.intakeAutomation(ctx, run.ID); ok {
		agentSecrets = auto.Secrets
	}
	if run.Purpose == api.PurposeScorer {
		factorySecrets = nil
		agentSecrets = nil
	}
	allow := secretNames(factorySecrets, agentSecrets)
	env := make(map[string]string, len(allow)+12)
	var values []string
	for _, name := range allow {
		value, err := s.resolveFactorySecret(ctx, run.FactoryID, name)
		if err != nil || value == "" {
			return nil, fmt.Errorf("server: secret %s is not configured: %w", name, err)
		}
		if name == "GH_TOKEN" && s.cfg.GitHubTokenMode == tokenModeApp {
			minted, err := s.mintRunToken(ctx, run, bound)
			if err != nil {
				return nil, err
			}
			value = minted
		}
		env[name] = value
		values = append(values, value)
	}
	token, err := newRunToken()
	if err != nil {
		return nil, err
	}
	if run.Prompt != "" {
		env["FACTORY_TASK_PROMPT"] = run.Prompt
	}
	if run.WorkItemID != "" {
		env["FACTORY_WORK_ITEM_ID"] = run.WorkItemID
	}
	if run.ConversationID != "" {
		env["FACTORY_CONVERSATION_ID"] = run.ConversationID
	}
	if run.Stage != "" {
		env["FACTORY_STAGE"] = run.Stage
	}
	turns := bound.agent.MaxTurns
	if turns <= 0 {
		turns = defaultMaxTurns
	}
	env["FACTORY_MAX_TURNS"] = strconv.Itoa(turns)
	base := strings.TrimRight(s.cfg.TaskServerURL, "/")
	env["FACTORY_EVENTS_URL"] = base + "/api/v1/agent/runs/" + run.ID + "/events:ingest"
	env["FACTORY_RUN_TOKEN"] = token
	values = append(values, token)
	if s.cfg.InferenceBaseURL != "" && !s.omitAmbientInference(run, bound) {
		env["OPENAI_BASE_URL"] = s.cfg.InferenceBaseURL
	}
	if s.cfg.InferenceAPIKey != "" && !s.omitAmbientInference(run, bound) {
		env["OPENAI_API_KEY"] = s.cfg.InferenceAPIKey
		values = append(values, s.cfg.InferenceAPIKey)
	}
	// The upstream worker copies EnvVars into the task container. The
	// harness reads this variable on every model call, including review.
	if formatted := inference.Format(s.cfg.InferenceExtraHeaders); formatted != "" && !s.omitAmbientInference(run, bound) {
		env[inference.ExtraHeadersEnv] = formatted
		values = append(values, inference.Values(s.cfg.InferenceExtraHeaders)...)
	}
	env["FACTORY_SECRET_VALUES"] = strings.Join(harness.RedactionNeedles(s.redactionValues(values)), "\n")
	// The task image has no git user (arbitrary uid, empty global config).
	// Git reads these instead of user.name, so the first commit can succeed.
	// An allowlisted secret of the same name is already in env and wins.
	setEnvDefault(env, "GIT_AUTHOR_NAME", defaultGitName)
	setEnvDefault(env, "GIT_AUTHOR_EMAIL", defaultGitEmail)
	setEnvDefault(env, "GIT_COMMITTER_NAME", defaultGitName)
	setEnvDefault(env, "GIT_COMMITTER_EMAIL", defaultGitEmail)
	if prepared.skillText != "" {
		env["FACTORY_SKILL_TEXT"] = prepared.skillText
	}
	if run.Purpose == api.PurposeImprovement && s.cfg.GitHubTokenMode == tokenModeApp && env["GH_TOKEN"] == "" {
		minted, err := s.mintImprovementTaskToken(ctx, run)
		if err != nil {
			return nil, err
		}
		env["GH_TOKEN"] = minted
		env["FACTORY_SECRET_VALUES"] = appendSecret(env["FACTORY_SECRET_VALUES"], minted)
	}
	if err := s.applyRoleFilesProof(ctx, run, env); err != nil {
		return nil, err
	}
	if err := s.attachEvidence(ctx, run, env); err != nil {
		return nil, err
	}
	if env[harness.EnvReviewHead] != "" {
		secret := env["GH_TOKEN"]
		delete(env, "GH_TOKEN")
		if secret != "" {
			env["FACTORY_SECRET_VALUES"] = removeNeedle(env["FACTORY_SECRET_VALUES"], secret)
		}
	}
	if s.evidenceAttempt != nil {
		if err := s.evidenceAttempt(); err != nil {
			return nil, err
		}
	}
	s.attachSpend(ctx, run, env)
	return env, nil
}

func appendSecret(list, value string) string {
	if value == "" {
		return list
	}
	if list == "" {
		return value
	}
	return list + "\n" + value
}

func setEnvDefault(env map[string]string, key, value string) {
	if env[key] == "" {
		env[key] = value
	}
}

// assignment sets AgentConfigSnapshot.IdleTimeoutMinutes when the bound
// agent, or the intake automation, has a positive idle timeout. The worker
// turns that into --idle-on-complete. factoryd does not build the harness
// argv. A zero timeout leaves the field unset, and the worker's bare flag
// means the container exits when the conversation ends.
func (s *Server) assignment(ctx context.Context, run store.Run, exec store.Execution, bound boundAgent, env map[string]string) protocol.TaskAssignment {
	prepared, prepErr := s.prepareMeasure(ctx, run, bound)
	if prepErr == nil {
		bound = prepared.bound
	}
	now := run.CreatedAt
	if now.IsZero() {
		now = s.now()
	}
	now = now.UTC()
	model := run.ModelID
	if model == "" {
		model = bound.agent.Model
	}
	if model == "" {
		if snap := s.snapshot(); snap.tree != nil {
			model = snap.tree.Factory.AgentDefaults.Model
		}
	}
	prompt := run.Prompt
	title := run.Title
	if title == "" {
		title = bound.name
	}
	image := bound.runner.DockerImage
	if image == "" {
		image = defaultDockerImage
	}
	asg := protocol.TaskAssignment{
		TaskID:       run.ID,
		ExecutionID:  exec.ID,
		DockerImage:  image,
		SidecarImage: defaultSidecarImage,
		EnvVars:      env,
		Task: &protocol.Task{
			ID:    run.ID,
			Title: title,
			Definition: protocol.TaskDefinition{
				Prompt: prompt,
			},
			CreatedAt: now,
			UpdatedAt: now,
			AgentConfigSnapshot: &protocol.AgentConfigSnapshot{
				BasePrompt: &prompt,
				ModelID:    &model,
			},
		},
	}
	minutes := s.effectiveIdleMinutes(ctx, run, bound)
	if minutes > 0 {
		asg.Task.AgentConfigSnapshot.IdleTimeoutMinutes = &minutes
	}
	if bound.runner.VCPUs > 0 || bound.runner.MemoryGB > 0 {
		asg.InstanceShape = &protocol.InstanceShape{Vcpus: bound.runner.VCPUs, MemoryGb: bound.runner.MemoryGB}
	}
	if prepErr == nil && prepared.skillSpec != "" {
		spec := prepared.skillSpec
		asg.Task.AgentConfigSnapshot.SkillSpec = &spec
	}
	if sha := strings.TrimSpace(env[harness.EnvReviewHead]); commitHex40(sha) {
		owner, repo, ok := reviewRemote(env[harness.EnvOriginURL])
		if ok {
			asg.Task.AgentConfigSnapshot.RepositoryHeadOverrides = []protocol.RepositoryHeadOverride{{
				CodeForge: "GITHUB",
				RepoOwner: owner,
				RepoName:  repo,
				Head: protocol.RepositoryHeadRef{
					Type:  protocol.RepositoryHeadTypeCommitSHA,
					Value: sha,
				},
			}}
		}
	} else {
		if prepErr == nil && len(prepared.overrides) > 0 {
			asg.Task.AgentConfigSnapshot.RepositoryHeadOverrides = prepared.overrides
		}
		if pinned, pinErr := s.invocationCheckoutOverrides(ctx, run.WorkItemID); pinErr == nil && len(pinned) > 0 {
			asg.Task.AgentConfigSnapshot.RepositoryHeadOverrides = append(
				asg.Task.AgentConfigSnapshot.RepositoryHeadOverrides, pinned...)
		}
	}
	if s.readOnlyForgeTarget(run) || readOnlyHarness(bound.agent.Harness) {
		asg = applyUntrustedConstraints(asg)
	}
	return asg
}

func reviewRemote(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimSuffix(strings.TrimSuffix(raw, "/"), ".git")
	const prefix = "https://github.com/"
	if !strings.HasPrefix(raw, prefix) {
		return "", "", false
	}
	owner, repo, ok := strings.Cut(strings.TrimPrefix(raw, prefix), "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", false
	}
	return owner, repo, true
}

func removeNeedle(list, needle string) string {
	if needle == "" || list == "" {
		return list
	}
	var kept []string
	for _, part := range strings.Split(list, "\n") {
		if part == "" || part == needle || strings.Contains(part, needle) {
			continue
		}
		kept = append(kept, part)
	}
	return strings.Join(kept, "\n")
}

func newRunToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("server: run token: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

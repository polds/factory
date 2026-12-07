package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/polds/factory/internal/api"
	"github.com/polds/factory/internal/client"
	"github.com/polds/factory/internal/coordination"
	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/invocation"
	"github.com/polds/factory/internal/store"
)

func TestNativeStageOwnerAdvance(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writePipeline(t, 1)
	}})
	ctx := context.Background()
	fac, err := env.srv.factory(ctx, "pipe")
	if err != nil {
		t.Fatal(err)
	}
	item, err := env.srv.store.CreateWorkItem(ctx, store.NewWorkItem{
		FactoryID: fac.ID, Source: store.SourceManual, Title: "native stage", Stage: store.StagePlanning,
	})
	if err != nil {
		t.Fatal(err)
	}
	row, err := env.srv.store.InsertInvocation(ctx, store.InsertInvocationParams{
		FactoryID: fac.ID, ProfileName: "scan", SourceOccurrenceKey: "native:stage:1",
		CanonicalDigest: "digest-stage", DefinitionDigest: "def", State: invocation.StateAccepted,
		Intent: "new", Priority: "interactive", WorkItemID: item.ID, NeutralStage: true,
		PrincipalJSON: json.RawMessage(`{"kind":"api-key","actor":"api-key"}`),
	})
	if err != nil || !row.Created {
		t.Fatalf("invocation %+v %v", row, err)
	}
	agents, err := env.srv.store.ListAgents(ctx, fac.ID)
	if err != nil || len(agents) == 0 {
		t.Fatalf("agents %+v %v", agents, err)
	}
	_, root, err := env.srv.store.OpenNativeTree(ctx, store.OpenTreeInput{
		FactoryID: fac.ID, InvocationID: row.Row.ID, AgentID: agents[0].ID,
		WorkItemID: item.ID, Stage: store.StagePlanning, Tree: serverProofTree(),
		CeilingCents: 2500, Slots: 2, MaxLive: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	lead, err := env.srv.store.DelegateNative(ctx, store.DelegateInput{
		FactoryID: fac.ID, InvocationID: row.Row.ID, ParentTaskID: root.ID,
		Assignee: "lead", IdempotencyKey: "lead",
	})
	if err != nil {
		t.Fatal(err)
	}
	child, err := coordination.ClaimActivation(ctx, env.srv.store, lead.Child.ID, store.ClaimInput{AgentID: agents[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	owner, err := coordination.ClaimActivation(ctx, env.srv.store, root.ID, store.ClaimInput{AgentID: agents[0].ID})
	if err != nil {
		t.Fatal(err)
	}
	leaseAndStartServer(t, env, child.RunID)
	if _, err := coordination.Complete(ctx, env.srv.store, lead.Child.ID, false); err != nil {
		t.Fatal(err)
	}
	env.srv.advanceAfterTerminal(ctx, child.RunID)
	got, err := env.srv.store.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.WorkItemOpen || got.Stage != store.StagePlanning {
		t.Fatalf("child advanced %+v", got)
	}
	leaseAndStartServer(t, env, owner.RunID)
	if _, err := coordination.Complete(ctx, env.srv.store, root.ID, false); err != nil {
		t.Fatal(err)
	}
	env.srv.advanceAfterTerminal(ctx, owner.RunID)
	got, err = env.srv.store.GetWorkItem(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != store.WorkItemComplete {
		t.Fatalf("owner left %+v", got)
	}
}

func TestNativeRuntimeHTTP(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writePipeline(t, 1)
	}})
	inv := env.postJSON(t, "/api/v1/factory/pipe/invocations", map[string]any{
		"sourceOccurrenceKey": "native:runtime:1",
		"intent":              "new",
		"priority":            "interactive",
	}, http.StatusCreated)
	invocationID, _ := inv["invocationId"].(string)
	c := &client.Client{BaseURL: env.base, APIKey: env.apiKey}
	ctx := context.Background()
	opened, err := c.OpenNativeTree(ctx, "pipe", invocationID, clientProofRequest())
	if err != nil || opened.StageOwner != "coordinator" || opened.RootTaskID == "" {
		t.Fatalf("open %+v %v", opened, err)
	}
	if _, err := c.DelegateNative(ctx, "pipe", opened.RootTaskID, client.NativeDelegateRequest{
		Assignee: "specialist-a", IdempotencyKey: "nope",
	}); err == nil || !strings.Contains(err.Error(), "delegation_denied") {
		t.Fatalf("delegate %v", err)
	}
	act, err := c.ActivateNative(ctx, "pipe", opened.RootTaskID, client.NativeActivateRequest{})
	if err != nil || act.RunID == "" || !act.StageOwner || act.Fence != 1 {
		t.Fatalf("activate %+v %v", act, err)
	}
	views, err := env.srv.ListNativeTrees(ctx, "pipe")
	if err != nil || len(views) != 1 || views[0].StageOwner != "coordinator" {
		t.Fatalf("views %+v %v", views, err)
	}
}

func leaseAndStartServer(t *testing.T, env *env, runID string) {
	t.Helper()
	ctx := context.Background()
	run, err := env.srv.store.GetRun(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status == store.StatusQueued {
		leased, err := env.srv.store.Lease(ctx, run.Pool, time.Minute, 8)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, row := range leased {
			if row.RunID == runID {
				found = true
			}
		}
		if !found {
			t.Fatalf("lease missed %s in %+v", runID, leased)
		}
	}
	if _, err := env.srv.store.StartExecution(ctx, runID, "stage-worker", tokenHash(runID)); err != nil {
		t.Fatal(err)
	}
}

func serverProofTree() definition.NativeTree {
	return definition.NativeTree{
		NativeHierarchy: true, Synthetic: true,
		MaxDepth: definition.NativeProofMaxDepth, AbsoluteMaxDepth: definition.NativeAbsoluteMaxDepth,
		Delegation: "direct_manager",
		Personas: []definition.NativePersona{
			{Name: "coordinator", Role: "manager"},
			{Name: "lead", ReportsTo: "coordinator", SpawnableBy: []string{"coordinator"}, Role: "manager"},
			{Name: "specialist-a", ReportsTo: "lead", SpawnableBy: []string{"lead"}, Role: "specialist"},
			{Name: "specialist-b", ReportsTo: "lead", SpawnableBy: []string{"lead"}, Role: "specialist"},
		},
	}
}

func clientProofRequest() client.NativeTreeRequest {
	tree := serverProofTree()
	req := client.NativeTreeRequest{
		MaxDepth: tree.MaxDepth, AbsoluteMaxDepth: tree.AbsoluteMaxDepth,
		Delegation: tree.Delegation, Synthetic: true, NativeHierarchy: true,
		CeilingCents: 2500, Slots: 2, MaxLive: 4,
	}
	for _, p := range tree.Personas {
		req.Personas = append(req.Personas, client.NativePersona{
			Name: p.Name, ReportsTo: p.ReportsTo, SpawnableBy: p.SpawnableBy, Role: p.Role,
		})
	}
	return req
}

func TestRoleFilesOpenRejectsZeroRates(t *testing.T) {
	if os.Getenv("FACTORY_TEST_DATABASE_URL") == "" {
		t.Skip("FACTORY_TEST_DATABASE_URL unset")
	}
	env := boot(t, bootOpts{definition: func(t *testing.T) string {
		return writeBundleDefinition(t, "")
	}})
	ctx := context.Background()
	fac, agentID, _, _ := nativeLeaseFixture(t, env, "pipe", "zero-rates-agent", store.StagePlanning)
	rootDir, _, pins := loadBundle(t)
	commitRoleSource(t, rootDir)
	tree := loadBundleTree(t, rootDir, pins)
	tree.SourceCommit = strings.TrimSpace(gitServer(t, rootDir, "rev-parse", "HEAD"))
	env.srv.PutRoleCache(fac.ID, tree.SourceCommit, rootDir)
	t.Setenv("FACTORY_ROLE_SOURCE", rootDir)
	cases := []struct {
		name  string
		rates *definition.InferenceRates
	}{
		{name: "lone", rates: zeroRateDoc("m", "0", "0")},
		{name: "sibling", rates: &definition.InferenceRates{
			PromptByteCap: 400000, MaxTokens: 8192,
			Models: []definition.ModelRate{
				{Name: "m", InputCostPerToken: "0", OutputCostPerToken: "0"},
				{Name: "f", InputCostPerToken: "0.000003", OutputCostPerToken: "0.000015"},
			},
		}},
		{name: "decimal", rates: zeroRateDoc("m", "0.0", "0.000")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id := nativeInvocation(t, env, fac.ID, "", "zero-rates-"+tc.name)
			beforeTasks := countQuery(t, env, `SELECT count(*) FROM native_tasks WHERE invocation_id = $1`, id)
			beforeLease := countQuery(t, env, `SELECT count(*) FROM budget_reservations WHERE invocation_id = $1`, id)
			setSnapshotRates(env, tc.rates)
			_, err := env.srv.OpenNativeTree(ctx, "pipe", id, apiTree(tree, agentID, ""))
			if err == nil || !strings.Contains(err.Error(), "inference rates") {
				t.Fatalf("open err %v", err)
			}
			if countQuery(t, env, `SELECT count(*) FROM native_tasks WHERE invocation_id = $1`, id) != beforeTasks {
				t.Fatal("open queued a task")
			}
			if countQuery(t, env, `SELECT count(*) FROM budget_reservations WHERE invocation_id = $1`, id) != beforeLease {
				t.Fatal("open wrote a lease")
			}
			if countQuery(t, env, `SELECT count(*) FROM native_policies WHERE invocation_id = $1`, id) != 0 {
				t.Fatal("open wrote a policy")
			}
		})
	}
	t.Run("legacy leaves rates empty", func(t *testing.T) {
		id := nativeInvocation(t, env, fac.ID, "", "zero-rates-legacy")
		setSnapshotRates(env, zeroRateDoc("m", "0", "0"))
		if err := env.srv.freezeOpen(ctx, fac.ID, id, definition.NativeTree{}, api.NativeTreeRequest{CeilingCents: 2500}); err != nil {
			t.Fatal(err)
		}
		frozen, err := env.srv.store.FrozenRun(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if len(frozen.RatesJSON) != 0 && string(frozen.RatesJSON) != "null" {
			t.Fatalf("froze %s", frozen.RatesJSON)
		}
		if countQuery(t, env, `SELECT count(*) FROM native_tasks WHERE invocation_id = $1`, id) != 0 {
			t.Fatal("legacy open queued a task")
		}
	})
}

func zeroRateDoc(name, in, out string) *definition.InferenceRates {
	return &definition.InferenceRates{
		PromptByteCap: 400000,
		MaxTokens:     8192,
		Models:        []definition.ModelRate{{Name: name, InputCostPerToken: in, OutputCostPerToken: out}},
	}
}

func setSnapshotRates(env *env, rates *definition.InferenceRates) {
	snap := env.srv.snapshot()
	if snap.tree.Factory.Inference == nil {
		snap.tree.Factory.Inference = &definition.Inference{}
	}
	snap.tree.Factory.Inference.Rates = rates
}

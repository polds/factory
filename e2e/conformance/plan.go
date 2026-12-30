package conformance

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/polds/factory/internal/definition"
)

// treeRoot is the seat whose reportsTo is empty.
func treeRoot(tree definition.NativeTree) (string, error) {
	var root string
	for _, persona := range tree.Personas {
		if persona.ReportsTo != "" {
			continue
		}
		if root != "" {
			return "", fmt.Errorf("native.root is required")
		}
		root = persona.Name
	}
	if root == "" {
		return "", fmt.Errorf("native.root is required")
	}
	return root, nil
}

// seatsBelow returns the seats from the assignee up to, but not including, the root.
// The first element is the root's direct report. The last is the assignee.
func seatsBelow(tree definition.NativeTree, assignee, root string) ([]string, error) {
	if strings.TrimSpace(assignee) == "" {
		return nil, fmt.Errorf("native.implementer is required")
	}
	byName := map[string]definition.NativePersona{}
	for _, persona := range tree.Personas {
		byName[persona.Name] = persona
	}
	if _, ok := byName[assignee]; !ok {
		return nil, fmt.Errorf("seat %s is not in the roster", assignee)
	}
	var chain []string
	cur := assignee
	seen := map[string]bool{}
	for cur != "" && cur != root {
		if seen[cur] {
			return nil, fmt.Errorf("roster cycle")
		}
		seen[cur] = true
		persona, ok := byName[cur]
		if !ok {
			return nil, fmt.Errorf("seat %s is not in the roster", cur)
		}
		chain = append([]string{cur}, chain...)
		cur = persona.ReportsTo
	}
	if cur != root || len(chain) == 0 {
		return nil, fmt.Errorf("native.root is required")
	}
	return chain, nil
}

// requireLivePlan fails before OpenNativeTree when the definition does not
// name the writer, the reviewer, the model, the title, or the goal.
func requireLivePlan(in ChainInput) error {
	if strings.TrimSpace(in.Tree.Implementer) == "" {
		return fmt.Errorf("native.implementer is required")
	}
	if strings.TrimSpace(in.Tree.Reviewer) == "" {
		return fmt.Errorf("native.reviewer is required")
	}
	if _, err := treeRoot(in.Tree); err != nil {
		return err
	}
	if _, err := seatsBelow(in.Tree, in.Tree.Implementer, mustRoot(in.Tree)); err != nil {
		return err
	}
	if strings.TrimSpace(in.Model) == "" {
		return fmt.Errorf("agentDefaults.model is required")
	}
	if strings.TrimSpace(in.Title) == "" {
		return fmt.Errorf("publish.title is required")
	}
	if strings.TrimSpace(in.Goal) == "" {
		return fmt.Errorf("goal is required")
	}
	return nil
}

func mustRoot(tree definition.NativeTree) string {
	root, _ := treeRoot(tree)
	return root
}

// factoryModel is the model the definition declares. agentDefaults.model wins.
// agentDefaults.harness.model is the declaration when model is empty; the two
// are mutually exclusive. The name must be priced in inference.rates.models.
// The first rates entry is not a model.
func factoryModel(factory definition.Factory) (string, error) {
	declared := strings.TrimSpace(factory.AgentDefaults.Model)
	harnessModel := ""
	if factory.AgentDefaults.Harness != nil {
		harnessModel = strings.TrimSpace(factory.AgentDefaults.Harness.Model)
	}
	if declared != "" && harnessModel != "" {
		return "", fmt.Errorf("agentDefaults.model is required")
	}
	name := declared
	if name == "" {
		name = harnessModel
	}
	if name == "" || name == "auto" {
		return "", fmt.Errorf("agentDefaults.model is required")
	}
	if factory.Inference == nil || factory.Inference.Rates == nil {
		return "", fmt.Errorf("model %s is not in inference.rates", name)
	}
	for _, model := range factory.Inference.Rates.Models {
		if strings.TrimSpace(model.Name) == name {
			return name, nil
		}
	}
	return "", fmt.Errorf("model %s is not in inference.rates", name)
}

// factorySpendPrice is this factory's frozen inference.rates document.
// factoryd still meters the process on one gateway price; that copy is
// applied in internal/server, which this driver does not change.
func factorySpendPrice(factory definition.Factory) (string, error) {
	if _, err := factoryModel(factory); err != nil {
		return "", err
	}
	raw, err := json.Marshal(factory.Inference.Rates)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func factoryTitle(factory definition.Factory) (string, error) {
	if factory.Publish == nil || strings.TrimSpace(factory.Publish.Title) == "" {
		return "", fmt.Errorf("publish.title is required")
	}
	return strings.TrimSpace(factory.Publish.Title), nil
}

func loadGoalFile(dir string) (string, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "goal.md"))
	if err != nil {
		return "", fmt.Errorf("goal is required")
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || !strings.Contains(text, "FACTORY_EVIDENCE_MUTATION") {
		return "", fmt.Errorf("goal is required")
	}
	return text, nil
}

func parseCeilingEnv(name string) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0, fmt.Errorf("%s is required", name)
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s is required", name)
	}
	return n, nil
}

// bindLiveCeilings reads the ceiling the workflow exported from the definition
// and the run request's own ceiling. The request is not copied from the definition.
func bindLiveCeilings(definitionCents int64, requestEnv, exportedEnv string) (int64, error) {
	exported, err := parseCeilingEnv(exportedEnv)
	if err != nil {
		return 0, err
	}
	if exported != definitionCents {
		return 0, fmt.Errorf("%s does not match the definition", exportedEnv)
	}
	request, err := parseCeilingEnv(requestEnv)
	if err != nil {
		return 0, err
	}
	if err := admitRequestCeiling(definitionCents, request); err != nil {
		return 0, err
	}
	return request, nil
}

func refuseWidgetFixture(path string) error {
	clean := filepath.Clean(path)
	if strings.HasSuffix(clean, filepath.Join("examples", "widget-factory")) {
		return fmt.Errorf("examples/widget-factory is not a live definition")
	}
	return nil
}

package tf

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Live installs when every input is present, then drives the two factories.
// A missing input returns before helm runs.
func Live(ctx context.Context, in Inputs, run Exec) (int, string) {
	if _, err := Plan(in); err != nil {
		return 1, err.Error()
	}
	if err := Execute(ctx, in, run); err != nil {
		return 1, err.Error() + "\n"
	}
	if err := waitRollout(ctx, in, run); err != nil {
		return 1, err.Error() + "\n"
	}
	return Drive(ctx, in, &http.Client{Timeout: 30 * time.Second})
}

func waitRollout(ctx context.Context, in Inputs, run Exec) error {
	if run == nil {
		return fmt.Errorf("installer is missing")
	}
	out, err := run(ctx, []string{
		"kubectl", "--context", strings.TrimSpace(in.Cluster),
		"--namespace", "factory", "rollout", "status", "deployment",
		"--timeout", strings.TrimSpace(in.DraftWait),
	})
	if err != nil {
		return fmt.Errorf("rollout: %s", clip(string(out), 200))
	}
	return nil
}

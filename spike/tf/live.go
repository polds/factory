package tf

import (
	"context"
	"net/http"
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
	return Drive(ctx, in, &http.Client{Timeout: 30 * time.Second})
}

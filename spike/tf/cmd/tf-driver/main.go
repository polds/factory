package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"

	"github.com/polds/factory/spike/tf"
)

func main() {
	code, text := tf.Live(context.Background(), tf.InputsFromEnv(os.Getenv), command)
	if _, err := fmt.Fprint(os.Stdout, text); err != nil {
		os.Exit(1)
	}
	os.Exit(code)
}

func command(ctx context.Context, argv []string) ([]byte, error) {
	if len(argv) == 0 {
		return nil, fmt.Errorf("empty command")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	return cmd.CombinedOutput()
}

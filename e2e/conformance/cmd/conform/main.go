package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	conformance "github.com/polds/factory/e2e/conformance"
)

func main() {
	if err := conformance.ReexecCleanDriver(); err != nil {
		fmt.Fprintln(os.Stderr, "driver re-exec failed")
		os.Exit(1)
	}
	if err := loadModelKey(); err != nil {
		fmt.Fprintln(os.Stderr, "model key")
		os.Exit(1)
	}
	if len(os.Args) < 2 || (os.Args[1] != "read-defs" && len(os.Args) != 2) {
		fmt.Fprintln(os.Stderr, "usage: conform offline|preflight|live|chain|publish|fetch-pin|read-defs")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "offline":
		if err := conformance.RunOffline(context.Background(), "preflight.json"); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		fmt.Println("conformance offline PASS")
	case "preflight", "live", "chain":
		if err := conformance.RunChecked(context.Background(), os.Args[1]); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
	case "publish":
		dir := strings.TrimSpace(os.Getenv("FACTORY_CHAIN_OUT"))
		if dir == "" {
			fmt.Fprintln(os.Stderr, "FACTORY_CHAIN_OUT is required")
			os.Exit(2)
		}
		if err := conformance.PublishFromDir(context.Background(), dir); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
	case "fetch-pin":
		if err := conformance.FetchPin(context.Background()); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
	case "read-defs":
		if len(os.Args) != 4 {
			fmt.Fprintln(os.Stderr, "usage: conform read-defs <definition> <second-definition>")
			os.Exit(2)
		}
		if err := conformance.ReadDefs(os.Args[2], os.Args[3]); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: conform offline|preflight|live|chain|publish|fetch-pin|read-defs")
		os.Exit(2)
	}
}

func loadModelKey() error {
	fd := strings.TrimSpace(os.Getenv("FACTORY_MODEL_KEY_FD"))
	if fd == "" {
		return nil
	}
	n, err := strconv.Atoi(fd)
	if err != nil || n < 0 {
		return err
	}
	file := os.NewFile(uintptr(n), "model-key")
	if file == nil {
		return os.ErrInvalid
	}
	body, err := io.ReadAll(io.LimitReader(file, 1<<20))
	_ = file.Close()
	if err != nil {
		return err
	}
	conformance.SetModelKey(strings.TrimSpace(string(body)))
	return nil
}

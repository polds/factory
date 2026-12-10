package ci_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestScanSecurityCheckScript(t *testing.T) {
	root := repoRoot(t)
	script := filepath.Join(root, "scripts", "ci", "scan-security-check.sh")
	out, err := exec.Command("bash", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PASS") {
		t.Fatalf("output: %s", out)
	}
}

func TestEgressKindSmokeTemplateOnly(t *testing.T) {
	root := repoRoot(t)
	script := filepath.Join(root, "scripts", "ci", "egress-kind-smoke.sh")
	cmd := exec.Command("bash", script)
	cmd.Env = append(os.Environ(), "FACTORY_EGRESS_KIND_SKIP=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestGoToolchainMatchRepo(t *testing.T) {
	script := toolchainScript(t)
	out, err := exec.Command("bash", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	text := string(out)
	for _, path := range []string{
		"deploy/factoryd/Dockerfile",
		"deploy/operator/Dockerfile",
		"deploy/scanner-runner/Dockerfile",
		"deploy/worker/Dockerfile",
		"spike/m1/task-image/Dockerfile",
		"spike/m5/factoryd-git.Dockerfile",
	} {
		if !strings.Contains(text, path) {
			t.Errorf("output missing %s\n%s", path, text)
		}
	}
}

func TestGoToolchainMatchFixtures(t *testing.T) {
	script := toolchainScript(t)
	const withToolchain = "module example.com/fixture\n\ngo 1.26.0\n\ntoolchain go1.26.11\n"
	const goLineOnly = "module example.com/fixture\n\ngo 1.26.11\n"
	tests := []struct {
		name       string
		gomod      string
		dockerfile string
		filename   string
		wantCode   int
		wantSubstr string
	}{
		{
			name:       "older",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.10 AS build\n",
			wantCode:   1,
			wantSubstr: "is older than 1.26.11",
		},
		{
			name:       "match",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.11 AS build\n",
			wantCode:   0,
		},
		{
			name:       "newer",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.27.0-bookworm AS build\n",
			wantCode:   0,
		},
		{
			name:       "newer-patch",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.12\n",
			wantCode:   0,
		},
		{
			name:       "floating-minor",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26 AS build\n",
			wantCode:   1,
			wantSubstr: "is older than 1.26.11",
		},
		{
			name:       "digest-pinned-match",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.11-alpine@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb AS build\n",
			wantCode:   0,
			wantSubstr: "@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb",
		},
		{
			name:       "digest-pinned-older",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.10@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa AS build\n",
			wantCode:   1,
			wantSubstr: "is older than 1.26.11",
		},
		{
			name:       "toolchain-not-go-line",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.0 AS build\n",
			wantCode:   1,
			wantSubstr: "is older than 1.26.11",
		},
		{
			name:       "fallback-go-line-older",
			gomod:      goLineOnly,
			dockerfile: "FROM golang:1.26.10\n",
			wantCode:   1,
			wantSubstr: "is older than 1.26.11",
		},
		{
			name:       "alpine-patch-suffix",
			gomod:      withToolchain,
			dockerfile: "FROM --platform=linux/amd64 golang:1.26.11-alpine3.22 AS build\n",
			wantCode:   0,
		},
		{
			name:       "older-after-other-stage",
			gomod:      withToolchain,
			dockerfile: "FROM busybox:1.36\nFROM golang:1.25.0 AS build\n",
			wantCode:   1,
			wantSubstr: "is older than 1.26.11",
		},
		{
			name:       "later-stage-older",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.11 AS build\nFROM golang:1.26.10 AS old\n",
			wantCode:   1,
			wantSubstr: "golang:1.26.10 (1.26.10) is older than 1.26.11",
		},
		{
			name:       "no-golang-stage",
			gomod:      withToolchain,
			dockerfile: "FROM busybox:1.36\n",
			wantCode:   0,
		},
		{
			name:       "unparseable-tag",
			gomod:      withToolchain,
			dockerfile: "FROM golang:latest\n",
			wantCode:   1,
			wantSubstr: "unparseable",
		},
		{
			name:       "continuation-older",
			gomod:      withToolchain,
			dockerfile: "FROM --platform=linux/amd64 \\\n    golang:1.26.9-alpine AS build\n",
			wantCode:   1,
			wantSubstr: "golang:1.26.9-alpine (1.26.9) is older than 1.26.11",
		},
		{
			name:       "continuation-second-stage",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.11 AS build\nFROM --platform=linux/amd64 \\\n    golang:1.26.9 AS old\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:2: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "continuation-match",
			gomod:      withToolchain,
			dockerfile: "FROM --platform=linux/amd64 \\\n    golang:1.26.11-alpine AS build\n",
			wantCode:   0,
			wantSubstr: "golang:1.26.11-alpine (1.26.11) >= 1.26.11",
		},
		{
			name:       "continuation-skipped-comment",
			gomod:      withToolchain,
			dockerfile: "FROM --platform=linux/amd64 \\\n# platform pin\n    golang:1.26.9 AS build\n",
			wantCode:   1,
			wantSubstr: "golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "continuation-blank-line",
			gomod:      withToolchain,
			dockerfile: "FROM --platform=linux/amd64 \\\n\n    golang:1.26.9 AS build\n",
			wantCode:   1,
			wantSubstr: "golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "continuation-trailing-blanks",
			gomod:      withToolchain,
			dockerfile: "FROM --platform=linux/amd64 \\   \n    golang:1.26.9 AS build\n",
			wantCode:   1,
			wantSubstr: "golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "comment-backslash-does-not-continue",
			gomod:      withToolchain,
			dockerfile: "# note \\\nFROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:2: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "registry-docker-io-library-older",
			gomod:      withToolchain,
			dockerfile: "FROM docker.io/library/golang:1.26.9-alpine AS b\n",
			wantCode:   1,
			wantSubstr: "docker.io/library/golang:1.26.9-alpine (1.26.9) is older than 1.26.11",
		},
		{
			name:       "registry-library-older",
			gomod:      withToolchain,
			dockerfile: "FROM library/golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "library/golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "registry-mirror-older",
			gomod:      withToolchain,
			dockerfile: "FROM mirror.gcr.io/library/golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "mirror.gcr.io/library/golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "registry-docker-io-older",
			gomod:      withToolchain,
			dockerfile: "FROM docker.io/golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "docker.io/golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "registry-port-older",
			gomod:      withToolchain,
			dockerfile: "FROM localhost:5000/library/golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "localhost:5000/library/golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "registry-qualified-match",
			gomod:      withToolchain,
			dockerfile: "FROM docker.io/library/golang:1.26.11 AS build\n",
			wantCode:   0,
			wantSubstr: "docker.io/library/golang:1.26.11 (1.26.11) >= 1.26.11",
		},
		{
			name:       "registry-case-insensitive",
			gomod:      withToolchain,
			dockerfile: "FROM Docker.IO/Library/Golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Docker.IO/Library/Golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "digest-only",
			gomod:      withToolchain,
			dockerfile: "FROM golang@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb AS b\n",
			wantCode:   1,
			wantSubstr: "unparseable golang image golang@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb",
		},
		{
			name:       "digest-only-registry",
			gomod:      withToolchain,
			dockerfile: "FROM mirror.gcr.io/library/golang@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb AS b\n",
			wantCode:   1,
			wantSubstr: "unparseable golang image mirror.gcr.io/library/golang@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb",
		},
		{
			name:       "filename-dockerfile-build",
			gomod:      withToolchain,
			filename:   "Dockerfile.build",
			dockerfile: "FROM golang:1.26.9 AS build\n",
			wantCode:   1,
			wantSubstr: "Dockerfile.build:1: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "filename-containerfile",
			gomod:      withToolchain,
			filename:   "Containerfile",
			dockerfile: "FROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Containerfile:1: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "filename-lowercase-dockerfile",
			gomod:      withToolchain,
			filename:   "dockerfile",
			dockerfile: "FROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "dockerfile:1: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "filename-containerfile-suffix",
			gomod:      withToolchain,
			filename:   "git.Containerfile",
			dockerfile: "FROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "git.Containerfile:1: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "not-official-namespace",
			gomod:      withToolchain,
			dockerfile: "FROM myteam/golang:1.26.9\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "not-official-extra-path",
			gomod:      withToolchain,
			dockerfile: "FROM example.com/team/golang:1.26.9\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "heredoc-copy-continued-from",
			gomod:      withToolchain,
			dockerfile: "FROM alpine:3.20\nCOPY <<EOF /tmp/x\nFROM \\\n  golang:1.26.9\nEOF\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "heredoc-run-plain-from",
			gomod:      withToolchain,
			dockerfile: "RUN <<EOF\nFROM golang:1.26.9\nEOF\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "heredoc-real-from-after",
			gomod:      withToolchain,
			dockerfile: "COPY <<EOF /tmp/x\necho kept\nEOF\nFROM golang:1.26.9 AS build\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:4: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "heredoc-backslash-does-not-pass-terminator",
			gomod:      withToolchain,
			dockerfile: "COPY <<EOF /tmp/x\necho \\\nEOF\nFROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:4: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "heredoc-json-does-not-hide-from",
			gomod:      withToolchain,
			dockerfile: "RUN [\"echo\", \"<<EOF\"]\nFROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:2: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "heredoc-quoted-chomp",
			gomod:      withToolchain,
			dockerfile: "COPY <<-\"EOF\" /tmp/x\n\tFROM golang:1.26.9\nEOF\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "heredoc-multiple-bodies",
			gomod:      withToolchain,
			dockerfile: "RUN <<A <<B\nignored\nA\nFROM golang:1.26.9\nB\nFROM alpine:3.20\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "heredoc-from-does-not-open",
			gomod:      withToolchain,
			dockerfile: "FROM golang:1.26.11 <<EOF\nFROM golang:1.26.9\nEOF\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:2: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "escape-backtick-continuation-older",
			gomod:      withToolchain,
			dockerfile: "# escape=`\nFROM `\n    golang:1.26.9-alpine AS build\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:2: golang:1.26.9-alpine (1.26.9) is older than 1.26.11",
		},
		{
			name:       "escape-backtick-ignores-backslash",
			gomod:      withToolchain,
			dockerfile: "# escape=`\nFROM \\\ngolang:1.26.11\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "escape-ignored-after-comment",
			gomod:      withToolchain,
			dockerfile: "# note\n# escape=`\nFROM \\\n  golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:3: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "escape-after-syntax",
			gomod:      withToolchain,
			dockerfile: "# syntax=docker/dockerfile:1\n# escape=`\nFROM `\n  golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:3: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "escape-doubled-backtick-not-continuation",
			gomod:      withToolchain,
			dockerfile: "# escape=`\nFROM golang:1.26.11``\nFROM golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Dockerfile:3: golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "ecr-docker-library-older",
			gomod:      withToolchain,
			dockerfile: "FROM public.ecr.aws/docker/library/golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "public.ecr.aws/docker/library/golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "ecr-docker-library-match",
			gomod:      withToolchain,
			dockerfile: "FROM public.ecr.aws/docker/library/golang:1.26.11-alpine AS build\n",
			wantCode:   0,
			wantSubstr: "public.ecr.aws/docker/library/golang:1.26.11-alpine (1.26.11) >= 1.26.11",
		},
		{
			name:       "ecr-docker-library-case",
			gomod:      withToolchain,
			dockerfile: "FROM Public.ECR.aws/Docker/Library/Golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "Public.ECR.aws/Docker/Library/Golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "ecr-docker-library-digest-only",
			gomod:      withToolchain,
			dockerfile: "FROM public.ecr.aws/docker/library/golang@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb AS b\n",
			wantCode:   1,
			wantSubstr: "unparseable golang image public.ecr.aws/docker/library/golang@sha256:ae52b5bc6ed045a9ed26ab03dc19327a802a9cc9aa8b27ed57f5c6b60579b0bb",
		},
		{
			name:       "registry-extra-library-older",
			gomod:      withToolchain,
			dockerfile: "FROM mirror.example/docker/library/golang:1.26.9\n",
			wantCode:   1,
			wantSubstr: "mirror.example/docker/library/golang:1.26.9 (1.26.9) is older than 1.26.11",
		},
		{
			name:       "ecr-extra-without-library",
			gomod:      withToolchain,
			dockerfile: "FROM public.ecr.aws/bitnami/golang:1.26.9\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
		{
			name:       "extra-two-components-not-golang",
			gomod:      withToolchain,
			dockerfile: "FROM example.com/a/b/library/golang:1.26.9\n",
			wantCode:   0,
			wantSubstr: "no FROM golang stages",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, out := runToolchainMatch(t, script, tt.gomod, tt.dockerfile, tt.filename)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d\n%s", code, tt.wantCode, out)
			}
			if tt.wantSubstr != "" && !strings.Contains(out, tt.wantSubstr) {
				t.Fatalf("output missing %q\n%s", tt.wantSubstr, out)
			}
		})
	}
}

func toolchainScript(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "scripts", "ci", "go-toolchain-match.sh")
}

func runToolchainMatch(t *testing.T, script, gomod, dockerfile, filename string) (int, string) {
	t.Helper()
	if filename == "" {
		filename = "Dockerfile"
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(gomod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(dockerfile), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script, dir)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), string(out)
	}
	t.Fatalf("%v\n%s", err, out)
	return -1, string(out)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

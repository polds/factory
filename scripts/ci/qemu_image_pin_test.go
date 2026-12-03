package ci_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestQEMUImagePinRepo(t *testing.T) {
	code, out := runQEMUPin(t, repoRoot(t))
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	const pin = "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:400a4873b838d1b89194d982c45e5fb3cda4593fbfd7e08a02e76b03b21166f0"
	if !strings.Contains(out, ".github/workflows/ci.yml:") || !strings.Contains(out, pin) {
		t.Fatalf("output missing pinned image\n%s", out)
	}
	if !strings.Contains(out, "qemu-image-pin: PASS") {
		t.Fatalf("output missing PASS\n%s", out)
	}
}

func TestQEMUImagePinFixtures(t *testing.T) {
	fake := "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("a", 64)
	latestDigest := "tonistiigi/binfmt:latest@sha256:" + strings.Repeat("a", 64)
	upper := "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("A", 64)
	wrapped := "          image: \"tonistiigi/binfmt:qemu-v10.2.3-68\\\n            @sha256:" + strings.Repeat("a", 64) + "\"\n"

	tests := []struct {
		name       string
		body       string
		wantCode   int
		wantSubstr string
	}{
		{
			name:       "unset",
			body:       qemuWorkflow(""),
			wantCode:   1,
			wantSubstr: "docker.io/tonistiigi/binfmt:latest floats",
		},
		{
			name:       "docker-io-latest",
			body:       qemuWorkflow("          image: docker.io/tonistiigi/binfmt:latest\n"),
			wantCode:   1,
			wantSubstr: "not tonistiigi/binfmt:<tag>@sha256:<digest>",
		},
		{
			name:       "latest-tag",
			body:       qemuWorkflow("          image: tonistiigi/binfmt:latest\n"),
			wantCode:   1,
			wantSubstr: "tag must not be latest",
		},
		{
			name:       "tag-without-digest",
			body:       qemuWorkflow("          image: tonistiigi/binfmt:qemu-v10.2.3\n"),
			wantCode:   1,
			wantSubstr: "not tonistiigi/binfmt:<tag>@sha256:<digest>",
		},
		{
			name:       "latest-with-digest",
			body:       qemuWorkflow("          image: " + latestDigest + "\n"),
			wantCode:   1,
			wantSubstr: "tag must not be latest",
		},
		{
			name:       "uppercase-digest",
			body:       qemuWorkflow("          image: " + upper + "\n"),
			wantCode:   1,
			wantSubstr: "not tonistiigi/binfmt:<tag>@sha256:<digest>",
		},
		{
			name:       "one-line-pin",
			body:       qemuWorkflow("          image: " + fake + "\n"),
			wantCode:   0,
			wantSubstr: fake,
		},
		{
			name:       "wrapped-pin",
			body:       qemuWorkflow(wrapped),
			wantCode:   0,
			wantSubstr: fake,
		},
		{
			name:       "single-quoted-pin",
			body:       qemuWorkflow("          image: '" + fake + "'\n"),
			wantCode:   0,
			wantSubstr: fake,
		},
		{
			name: "image-before-uses",
			body: "" +
				"jobs:\n  arch:\n    steps:\n" +
				"      - name: Enable arm64 emulation\n" +
				"        with:\n" +
				"          image: " + fake + "\n" +
				"        uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n",
			wantCode:   0,
			wantSubstr: fake,
		},
		{
			name: "next-step-image-does-not-count",
			body: "" +
				"jobs:\n  arch:\n    steps:\n" +
				"      - name: Enable arm64 emulation\n" +
				"        uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n" +
				"        with:\n" +
				"          platforms: arm64\n" +
				"      - name: other\n" +
				"        run: echo ok\n" +
				"        with:\n" +
				"          image: " + fake + "\n",
			wantCode:   1,
			wantSubstr: "image input is unset",
		},
		{
			name: "second-use-unpinned",
			body: "" +
				"jobs:\n  arch:\n    steps:\n" +
				"      - uses: docker/setup-qemu-action@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n" +
				"        with:\n" +
				"          image: " + fake + "\n" +
				"      - uses: docker/setup-qemu-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n" +
				"        with:\n" +
				"          platforms: arm64\n",
			wantCode:   1,
			wantSubstr: "image input is unset",
		},
		{
			name: "comment-and-run-script-are-not-uses",
			body: "" +
				"# uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1\n" +
				"jobs:\n  arch:\n    steps:\n" +
				"      - run: |\n" +
				"          echo uses: docker/setup-qemu-action@abc\n" +
				"          uses: docker/setup-qemu-action@abc\n",
			wantCode:   0,
			wantSubstr: "qemu-image-pin: PASS",
		},
		{
			name: "inline-with",
			body: "" +
				"jobs:\n  arch:\n    steps:\n" +
				"      - uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n" +
				"        with: {platforms: arm64, image: " + fake + "}\n",
			wantCode:   1,
			wantSubstr: "could not parse image input",
		},
		{
			name:       "other-repository",
			body:       qemuWorkflow("          image: crazymax/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("b", 64) + "\n"),
			wantCode:   1,
			wantSubstr: "not tonistiigi/binfmt:<tag>@sha256:<digest>",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeWorkflow(t, root, ".github/workflows/ci.yml", tt.body)
			code, out := runQEMUPin(t, root)
			if code != tt.wantCode {
				t.Fatalf("exit %d, want %d\n%s", code, tt.wantCode, out)
			}
			if tt.wantSubstr != "" && !strings.Contains(out, tt.wantSubstr) {
				t.Fatalf("output missing %q\n%s", tt.wantSubstr, out)
			}
			if tt.wantCode == 0 && !strings.Contains(out, "qemu-image-pin: PASS") {
				t.Fatalf("output missing PASS\n%s", out)
			}
			if tt.wantCode != 0 && strings.Contains(out, "qemu-image-pin: PASS") {
				t.Fatalf("unexpected PASS\n%s", out)
			}
		})
	}
}

func TestQEMUImagePinOutsideWorkflows(t *testing.T) {
	fake := "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("a", 64)
	root := t.TempDir()
	writeWorkflow(t, root, ".github/workflows/ci.yml", qemuWorkflow("          image: "+fake+"\n"))
	writeWorkflow(t, root, ".github/actions/qemu/action.yml", ""+
		"runs:\n  using: composite\n  steps:\n"+
		"    - uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n"+
		"      with:\n"+
		"        platforms: arm64\n")
	code, out := runQEMUPin(t, root)
	if code != 1 {
		t.Fatalf("exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, ".github/actions/qemu/action.yml:") || !strings.Contains(out, "image input is unset") {
		t.Fatalf("output: %s", out)
	}
	if strings.Contains(out, "qemu-image-pin: PASS") {
		t.Fatalf("unexpected PASS\n%s", out)
	}
}

func TestQEMUImagePinMissingGitHubDir(t *testing.T) {
	code, out := runQEMUPin(t, t.TempDir())
	if code != 2 {
		t.Fatalf("exit %d, want 2\n%s", code, out)
	}
}

func qemuWorkflow(imageLine string) string {
	return "" +
		"jobs:\n  arch:\n    steps:\n" +
		"      - name: Enable arm64 emulation\n" +
		"        uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n" +
		"        with:\n" +
		"          platforms: arm64\n" +
		imageLine
}

func writeWorkflow(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(body, "\n") {
		body += "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func runQEMUPin(t *testing.T, root string) (int, string) {
	t.Helper()
	script := filepath.Join(repoRoot(t), "scripts", "ci", "qemu-image-pin.sh")
	cmd := exec.Command("bash", script, root)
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

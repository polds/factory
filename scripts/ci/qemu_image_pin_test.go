package ci_test

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// actionRef matches a setup-qemu-action use. The owner is case-insensitive
// because Docker/setup-qemu-action is the same action reference.
var actionRef = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])setup-qemu-action@`)

// pinRef is a direct with.image value. docker.io/ is optional. latest floats.
var pinRef = regexp.MustCompile(`^(?:docker\.io/)?tonistiigi/binfmt:([A-Za-z0-9_][A-Za-z0-9_.-]{0,127})@sha256:[0-9a-f]{64}$`)

// qemuPin is one direct with.image that passed the pin check.
type qemuPin struct {
	File  string
	Line  int
	Image string
}

type qemuResult struct {
	Pins []qemuPin
	Errs []string
}

func (r *qemuResult) fail(format string, args ...any) {
	r.Errs = append(r.Errs, fmt.Sprintf(format, args...))
}

func checkQEMUImagePins(root string) (qemuResult, error) {
	github := filepath.Join(root, ".github")
	info, err := os.Stat(github)
	if err != nil || !info.IsDir() {
		return qemuResult{}, fmt.Errorf("qemu-image-pin: no %s", github)
	}
	var files []string
	err = filepath.WalkDir(github, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yml", ".yaml":
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		return qemuResult{}, err
	}
	sort.Strings(files)
	var res qemuResult
	for _, path := range files {
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return qemuResult{}, relErr
		}
		checkQEMUFile(path, filepath.ToSlash(rel), &res)
	}
	return res, nil
}

func checkQEMUFile(path, rel string, res *qemuResult) {
	body, err := os.ReadFile(path)
	if err != nil {
		res.fail("%s:1: %v", rel, err)
		return
	}
	norm := strings.ReplaceAll(string(body), "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	lines := strings.Split(norm, "\n")
	checked := map[int]struct{}{}
	dec := yaml.NewDecoder(strings.NewReader(norm))
	for {
		var doc yaml.Node
		err = dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			res.fail("%s:1: could not parse YAML: %v", rel, err)
			break
		}
		walkQEMU(&doc, map[*yaml.Node]bool{}, lines, rel, res, checked)
	}
	noteUnattributed(rel, lines, checked, res)
}

func walkQEMU(n *yaml.Node, seen map[*yaml.Node]bool, lines []string, rel string, res *qemuResult, checked map[int]struct{}) {
	if n == nil || seen[n] {
		return
	}
	seen[n] = true
	if n.Kind == yaml.AliasNode {
		walkQEMU(n.Alias, seen, lines, rel, res, checked)
		return
	}
	if n.Kind == yaml.MappingNode {
		for _, uses := range directValues(n, "uses") {
			val, ok := scalarString(uses)
			if ok && actionRef.MatchString(val) {
				checkQEMUStep(n, uses, lines, rel, res, checked)
			}
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			walkQEMU(n.Content[i+1], seen, lines, rel, res, checked)
		}
		return
	}
	if n.Kind == yaml.DocumentNode || n.Kind == yaml.SequenceNode {
		for _, child := range n.Content {
			walkQEMU(child, seen, lines, rel, res, checked)
		}
		return
	}
	if n.Kind == yaml.ScalarNode {
		return
	}
	res.fail("%s:%d: unknown YAML node", rel, nodeLine(n))
}

func checkQEMUStep(step, uses *yaml.Node, lines []string, rel string, res *qemuResult, checked map[int]struct{}) {
	markChecked(uses, checked)
	withs := directValues(step, "with")
	var images []*yaml.Node
	if len(withs) == 1 {
		images = directValues(withs[0], "image")
	}
	if len(images) == 0 {
		res.fail("%s:%d: setup-qemu-action image input is unset; the default docker.io/tonistiigi/binfmt:latest floats", rel, nodeLine(uses))
		return
	}
	if len(images) != 1 {
		res.fail("%s:%d: more than one direct with.image", rel, nodeLine(images[0]))
		return
	}
	img := images[0]
	val, ok := scalarString(img)
	if !ok || val == "" || !pinOK(val) {
		shown := val
		if !ok || val == "" {
			shown = "<empty>"
		}
		res.fail("%s:%d: image %s is not tonistiigi/binfmt:<tag>@sha256:<digest> (tag must not be latest)", rel, nodeLine(img), shown)
		return
	}
	if !sourceHasValue(lines, img, val) {
		res.fail("%s:%d: image value is split across lines", rel, nodeLine(img))
		return
	}
	res.Pins = append(res.Pins, qemuPin{
		File:  rel,
		Line:  nodeLine(img),
		Image: val,
	})
}

func noteUnattributed(rel string, lines []string, checked map[int]struct{}, res *qemuResult) {
	for i, line := range lines {
		if !strings.Contains(strings.ToLower(line), "setup-qemu-action@") {
			continue
		}
		if _, ok := checked[i+1]; ok {
			continue
		}
		res.fail("%s:%d: setup-qemu-action@ is not a checked step", rel, i+1)
	}
}

func sourceHasValue(lines []string, n *yaml.Node, val string) bool {
	if strings.Contains(lineAt(lines, nodeLine(n)), val) {
		return true
	}
	resolved := resolveYAML(n)
	return resolved != nil && resolved != n && strings.Contains(lineAt(lines, resolved.Line), val)
}

func lineAt(lines []string, line int) string {
	if line <= 0 || line > len(lines) {
		return ""
	}
	return lines[line-1]
}

func pinOK(val string) bool {
	match := pinRef.FindStringSubmatch(val)
	if match == nil {
		return false
	}
	return !strings.EqualFold(match[1], "latest")
}

func directValues(m *yaml.Node, key string) []*yaml.Node {
	m = resolveYAML(m)
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	var out []*yaml.Node
	for i := 0; i+1 < len(m.Content); i += 2 {
		k := resolveYAML(m.Content[i])
		if k != nil && k.Kind == yaml.ScalarNode && k.Value == key {
			out = append(out, m.Content[i+1])
		}
	}
	return out
}

func scalarString(n *yaml.Node) (string, bool) {
	n = resolveYAML(n)
	if n == nil || n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		return "", false
	}
	return n.Value, true
}

func resolveYAML(n *yaml.Node) *yaml.Node {
	seen := map[*yaml.Node]bool{}
	for n != nil && n.Kind == yaml.AliasNode {
		if seen[n] {
			return nil
		}
		seen[n] = true
		n = n.Alias
	}
	return n
}

func markChecked(n *yaml.Node, checked map[int]struct{}) {
	markRange(n, checked)
	if resolved := resolveYAML(n); resolved != nil && resolved != n {
		markRange(resolved, checked)
	}
}

func markRange(n *yaml.Node, checked map[int]struct{}) {
	if n == nil || n.Line <= 0 {
		return
	}
	extra := strings.Count(n.Value, "\n")
	for line := n.Line; line <= n.Line+extra; line++ {
		checked[line] = struct{}{}
	}
}

func nodeLine(n *yaml.Node) int {
	if n == nil {
		return 1
	}
	if n.Line > 0 {
		return n.Line
	}
	if resolved := resolveYAML(n); resolved != nil && resolved.Line > 0 {
		return resolved.Line
	}
	return 1
}

// TestQEMUImagePinRepo derives the expected binfmt image from the workflow
// pin checkQEMUImagePins parses. A digest bump edits that workflow only.
// A missing, tag-only, or malformed pin fails.
func TestQEMUImagePinRepo(t *testing.T) {
	root := repoRoot(t)
	res, err := checkQEMUImagePins(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errs) != 0 {
		t.Fatalf("errs: %s", strings.Join(res.Errs, "\n"))
	}
	if len(res.Pins) == 0 {
		t.Fatal("no pins")
	}
	var pin qemuPin
	sawCI := false
	for _, got := range res.Pins {
		if got.File != ".github/workflows/ci.yml" {
			continue
		}
		if sawCI {
			t.Fatalf("ci.yml pin twice: %+v", got)
		}
		pin = got
		sawCI = true
	}
	if !sawCI {
		t.Fatalf("ci.yml pin missing: %+v", res.Pins)
	}
	body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(pin.File)))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if !strings.Contains(lineAt(lines, pin.Line), pin.Image) {
		t.Fatalf("line %d is not the direct with.image value:\n%s", pin.Line, lineAt(lines, pin.Line))
	}
	// Another workflow may repeat the image parsed from ci.yml. A different
	// tag or digest still fails. The digest itself stays out of this file.
	for _, got := range res.Pins {
		if got.Image != pin.Image {
			t.Fatalf("pin %s:%d image %s is not the ci.yml pin %s", got.File, got.Line, got.Image, pin.Image)
		}
		if got.File == pin.File && got.Line == pin.Line {
			continue
		}
		other, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(got.File)))
		if err != nil {
			t.Fatal(err)
		}
		otherLines := strings.Split(strings.ReplaceAll(string(other), "\r\n", "\n"), "\n")
		if !strings.Contains(lineAt(otherLines, got.Line), got.Image) {
			t.Fatalf("line %d is not the direct with.image value:\n%s", got.Line, lineAt(otherLines, got.Line))
		}
	}
	at := strings.LastIndex(pin.Image, "@sha256:")
	if at < 0 || at+len("@sha256:") >= len(pin.Image) {
		t.Fatalf("derived pin %s has no digest", pin.Image)
	}
	digest := pin.Image[at+len("@sha256:"):]
	src, err := os.ReadFile(filepath.Join(root, "scripts/ci/qemu_image_pin_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), digest) {
		t.Fatalf("workflow digest is hard-coded in qemu_image_pin_test.go; derive it from the workflow pin")
	}
	tag := pin.Image[:at]
	alt := strings.Repeat("a", len(digest))
	if alt == digest {
		alt = strings.Repeat("b", len(digest))
	}
	tests := []struct {
		name       string
		image      string
		wantOK     bool
		wantSubstr string
	}{
		{name: "real", image: pin.Image, wantOK: true},
		{name: "bumped-digest", image: tag + "@sha256:" + alt, wantOK: true},
		{name: "missing", wantSubstr: "image input is unset"},
		{name: "unpinned", image: tag, wantSubstr: "not tonistiigi/binfmt"},
		{name: "malformed", image: tag + "@sha256:" + digest[:len(digest)-1] + "g", wantSubstr: "not tonistiigi/binfmt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scratch := t.TempDir()
			mutated, ok := mutateWorkflowImage(text, pin.Line, pin.Image, tt.image)
			if !ok {
				t.Fatalf("workflow pin %s not on line %d", pin.Image, pin.Line)
			}
			writeWorkflow(t, scratch, pin.File, mutated)
			got, gotErr := checkQEMUImagePins(scratch)
			if gotErr != nil {
				t.Fatal(gotErr)
			}
			joined := strings.Join(got.Errs, "\n")
			if tt.wantOK {
				if joined != "" {
					t.Fatalf("errs: %s", joined)
				}
				if len(got.Pins) != 1 || got.Pins[0].Image != tt.image || got.Pins[0].File != pin.File {
					t.Fatalf("pins: %+v", got.Pins)
				}
				return
			}
			if joined == "" || !strings.Contains(joined, tt.wantSubstr) {
				t.Fatalf("missing %q\nerrs: %s\npins: %+v", tt.wantSubstr, joined, got.Pins)
			}
			if len(got.Pins) != 0 {
				t.Fatalf("pins: %+v\n%s", got.Pins, joined)
			}
		})
	}
}

func TestQEMUImagePinFixtures(t *testing.T) {
	fake := "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("a", 64)
	latestDigest := "tonistiigi/binfmt:latest@sha256:" + strings.Repeat("b", 64)
	upper := "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("A", 64)
	dockerHub := "docker.io/" + fake
	uses := "docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0"
	flowUses := "docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1"

	tests := []struct {
		name       string
		body       string
		wantOK     bool
		wantImage  string
		wantPins   int
		wantSubstr string
		noPins     bool
	}{
		{
			name:       "base-ci-unpinned",
			body:       stepUses(uses, "          platforms: arm64\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:       "with-extra-image",
			body:       stepUses(uses, "          extra:\n            image: "+fake+"\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:       "env-image-flow-with",
			body:       stepDoc("      - uses: " + uses + "\n        env:\n          image: " + fake + "\n        with: {platforms: arm64}\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:       "image-inside-run-block",
			body:       stepDoc("      - uses: " + uses + "\n        run: |\n          image: " + fake + "\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:      "direct-pin-and-nested-image",
			body:      stepUses(uses, "          image: "+fake+"\n          extra:\n            image: not-a-pin\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:       "flow-step-no-image",
			body:       "jobs:\n  arch:\n    steps:\n      - {uses: " + flowUses + ", with: {platforms: arm64}}\n",
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:       "flow-steps-sequence-no-image",
			body:       "jobs:\n  arch:\n    steps: [{uses: " + flowUses + ", with: {platforms: arm64}}]\n",
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:      "flow-step-direct-image",
			body:      "jobs:\n  arch:\n    steps:\n      - {uses: " + flowUses + ", with: {image: " + fake + "}}\n",
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:       "mixed-case-owner-unset",
			body:       stepDoc("      - uses: Docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1\n        with:\n          platforms: arm64\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:       "quoted-uses-unset",
			body:       stepDoc("      - \"uses\": docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1\n        \"with\":\n          platforms: arm64\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:      "quoted-uses-direct-image",
			body:      stepDoc("      - \"uses\": docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1\n        \"with\":\n          \"image\": " + fake + "\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:       "comment-line-unattributed",
			body:       "# docker/setup-qemu-action@abc\n" + stepUses(uses, "          image: "+fake+"\n"),
			wantSubstr: "not a checked step",
		},
		{
			name:      "with-comment-direct-pin",
			body:      stepDoc("      - uses: " + uses + "\n        with: # comment\n          image: " + fake + "\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:      "docker-io-prefix",
			body:      stepUses(uses, "          image: "+dockerHub+"\n"),
			wantOK:    true,
			wantImage: dockerHub,
			wantPins:  1,
		},
		{
			name:      "run-block-comment-header",
			body:      stepDoc("      - run: | # comment\n          echo ok\n      - uses: " + uses + "\n        with:\n          image: " + fake + "\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:       "plain-scalar-continuation",
			body:       stepDoc("      - uses: " + uses + "\n        with:\n          image: tonistiigi/binfmt:qemu-v10.2.3-68\n            @sha256:" + strings.Repeat("c", 64) + "\n"),
			wantSubstr: "68 @sha256:",
			noPins:     true,
		},
		{
			name:       "quoted-continuation",
			body:       stepDoc("      - uses: " + uses + "\n        with:\n          image: \"tonistiigi/binfmt:qemu-v10.2.3-68\\\n            @sha256:" + strings.Repeat("e", 64) + "\"\n"),
			wantSubstr: "split across lines",
			noPins:     true,
		},
		{
			name:       "latest-tag",
			body:       stepUses(uses, "          image: tonistiigi/binfmt:latest\n"),
			wantSubstr: "tag must not be latest",
			noPins:     true,
		},
		{
			name:       "latest-with-digest",
			body:       stepUses(uses, "          image: "+latestDigest+"\n"),
			wantSubstr: "tag must not be latest",
			noPins:     true,
		},
		{
			name:       "tag-without-digest",
			body:       stepUses(uses, "          image: tonistiigi/binfmt:qemu-v10.2.3\n"),
			wantSubstr: "not tonistiigi/binfmt",
			noPins:     true,
		},
		{
			name:       "uppercase-digest",
			body:       stepUses(uses, "          image: "+upper+"\n"),
			wantSubstr: "not tonistiigi/binfmt",
			noPins:     true,
		},
		{
			name:       "other-repository",
			body:       stepUses(uses, "          image: crazymax/binfmt:qemu-v10.2.3-68@sha256:"+strings.Repeat("d", 64)+"\n"),
			wantSubstr: "not tonistiigi/binfmt",
			noPins:     true,
		},
		{
			name:      "one-line-pin",
			body:      stepUses(uses, "          image: "+fake+"\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:      "single-quoted-pin",
			body:      stepUses(uses, "          image: '"+fake+"'\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:      "image-before-uses",
			body:      stepDoc("      - name: Enable arm64 emulation\n        with:\n          image: " + fake + "\n        uses: " + uses + "\n"),
			wantOK:    true,
			wantImage: fake,
			wantPins:  1,
		},
		{
			name:       "next-step-image-does-not-count",
			body:       stepDoc("      - uses: " + uses + "\n        with:\n          platforms: arm64\n      - name: other\n        with:\n          image: " + fake + "\n"),
			wantSubstr: "image input is unset",
			noPins:     true,
		},
		{
			name:       "second-use-unpinned",
			body:       stepDoc("      - uses: docker/setup-qemu-action@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n        with:\n          image: " + fake + "\n      - uses: docker/setup-qemu-action@bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n        with:\n          platforms: arm64\n"),
			wantSubstr: "image input is unset",
		},
		{
			name:       "run-script-mention-unattributed",
			body:       stepDoc("      - run: |\n          echo docker/setup-qemu-action@abc\n"),
			wantSubstr: "not a checked step",
			noPins:     true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeWorkflow(t, root, ".github/workflows/ci.yml", tt.body)
			res, err := checkQEMUImagePins(root)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(res.Errs, "\n")
			if tt.wantOK {
				if joined != "" {
					t.Fatalf("errs: %s", joined)
				}
				if len(res.Pins) != tt.wantPins {
					t.Fatalf("pins: %+v", res.Pins)
				}
				if tt.wantImage != "" && res.Pins[0].Image != tt.wantImage {
					t.Fatalf("image: %+v", res.Pins[0])
				}
				return
			}
			if joined == "" {
				t.Fatalf("expected failure, pins %+v", res.Pins)
			}
			if tt.wantSubstr != "" && !strings.Contains(joined, tt.wantSubstr) {
				t.Fatalf("missing %q\n%s", tt.wantSubstr, joined)
			}
			if tt.noPins && len(res.Pins) != 0 {
				t.Fatalf("pins: %+v\n%s", res.Pins, joined)
			}
		})
	}
}

func TestQEMUImagePinOutsideWorkflows(t *testing.T) {
	fake := "tonistiigi/binfmt:qemu-v10.2.3-68@sha256:" + strings.Repeat("a", 64)
	root := t.TempDir()
	writeWorkflow(t, root, ".github/workflows/ci.yml", stepUses(
		"docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0",
		"          image: "+fake+"\n",
	))
	writeWorkflow(t, root, ".github/actions/qemu/action.yml", ""+
		"runs:\n  using: composite\n  steps:\n"+
		"    - uses: docker/setup-qemu-action@99012661954931238ded8c8b007157a8430204e1 # v4.4.0\n"+
		"      with:\n"+
		"        platforms: arm64\n")
	res, err := checkQEMUImagePins(root)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(res.Errs, "\n")
	if !strings.Contains(joined, ".github/actions/qemu/action.yml:") || !strings.Contains(joined, "image input is unset") {
		t.Fatalf("errs: %s", joined)
	}
}

func TestQEMUImagePinMissingGitHubDir(t *testing.T) {
	_, err := checkQEMUImagePins(t.TempDir())
	if err == nil {
		t.Fatal("expected error")
	}
}

// mutateWorkflowImage rewrites the direct image line the checker attributed.
// An empty next removes that line.
func mutateWorkflowImage(text string, line int, old, next string) (string, bool) {
	lines := strings.Split(text, "\n")
	idx := line - 1
	if idx < 0 || idx >= len(lines) || !strings.Contains(lines[idx], old) {
		return "", false
	}
	if next == "" {
		lines = append(lines[:idx], lines[idx+1:]...)
	} else {
		lines[idx] = strings.Replace(lines[idx], old, next, 1)
	}
	return strings.Join(lines, "\n"), true
}

func stepDoc(steps string) string {
	return "jobs:\n  arch:\n    steps:\n" + steps
}

func stepUses(uses, withBody string) string {
	return stepDoc("      - name: Enable arm64 emulation\n        uses: " + uses + "\n        with:\n" + withBody)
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

package conformance

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestPublishFromDirTwoPins(t *testing.T) {
	ctx := context.Background()
	pinA, headA, dirA := pinnedBundle(t, "pkg-a/note.go", "package pkga\n")
	pinB, headB, dirB := pinnedBundle(t, "pkg-b/note.go", "package pkgb\n")
	project := t.TempDir()
	seedBare(t, project, "acme/primary.git", dirA)
	seedBare(t, project, "example/widget.git", dirB)
	root := t.TempDir()
	placeManifest(t, filepath.Join(root, "alpha"), dirA, headA, pinA, "alpha", "acme/primary", "factory/draft-a-", "Alpha draft", "pkg-a", "pkg-a/note.go")
	placeManifest(t, filepath.Join(root, "beta"), dirB, headB, pinB, "beta", "example/widget", "factory/draft-b-", "Beta draft", "pkg-b", "pkg-b/note.go")
	var mu sync.Mutex
	var bodies []string
	var repos []string
	token := "ghs_two_pin_not_a_secret"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/installation"):
			_, _ = io.WriteString(w, `{"id":7,"repository_selection":"selected","permissions":{"contents":"write","pull_requests":"write"}}`)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/access_tokens"):
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"token":"`+token+`"}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls"):
			raw, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			var body struct {
				Head  string `json:"head"`
				Body  string `json:"body"`
				Draft bool   `json:"draft"`
			}
			_ = json.Unmarshal(raw, &body)
			repoPath := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/repos/"), "/pulls")
			sha := revParse(filepath.Join(project, repoPath+".git"), "refs/heads/"+body.Head)
			mu.Lock()
			bodies = append(bodies, body.Body)
			repos = append(repos, repoPath)
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"draft":true,"head":{"sha":"`+sha+`"}}`)
		case strings.Contains(r.URL.Path, ".git/"):
			serveGitHTTP(w, r, project)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemText := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	t.Setenv("M6_GITHUB_APP_ID", "4242")
	t.Setenv("M6_GITHUB_APP_PRIVATE_KEY", pemText)
	t.Setenv("FACTORY_GITHUB_API_BASE", srv.URL)
	t.Setenv("FACTORY_PRIMARY_NAME", "alpha")
	t.Setenv("SECOND_NAME", "beta")
	t.Setenv("PRIMARY_REPO", "acme/primary")
	t.Setenv("SECOND_REPO", "example/widget")
	t.Setenv("PRIMARY_REF_PREFIX", "factory/draft-a-")
	t.Setenv("SECOND_REF_PREFIX", "factory/draft-b-")
	t.Setenv("PRIMARY_PIN", pinA)
	t.Setenv("SECOND_PIN", pinB)
	t.Setenv("PRIMARY_ISSUE_KEY", "acme#1")
	t.Setenv("SECOND_ISSUE_KEY", "widget#2")
	t.Setenv("PRIMARY_EVIDENCE_PACKAGE", "pkg-a")
	t.Setenv("SECOND_EVIDENCE_PACKAGE", "pkg-b")
	t.Setenv("PRIMARY_EVIDENCE_MUTATION", "pkg-a/note.go")
	t.Setenv("SECOND_EVIDENCE_MUTATION", "pkg-b/note.go")
	t.Setenv("PRIMARY_ROLE_REPO", "acme/primary")
	t.Setenv("SECOND_ROLE_REPO", "example/widget")
	// The publish job's read-defs leaves these at the primary. The second
	// manifest must not be checked against them.
	t.Setenv("ROLE_PIN", pinA)
	t.Setenv("FACTORY_PUBLISH_DRAFT_REPO", "acme/primary")
	t.Setenv("FACTORY_REF_PREFIX", "factory/draft-a-")
	t.Setenv("FACTORY_EVIDENCE_PACKAGE", "pkg-a")
	t.Setenv("FACTORY_EVIDENCE_MUTATION", "pkg-a/note.go")
	t.Setenv("FACTORY_ISSUE_KEY", "acme#1")
	t.Setenv("FACTORY_ROLE_SOURCE_REPO", "acme/primary")
	if err := PublishFromDir(ctx, root); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(repos, "|") != "acme/primary|example/widget" {
		t.Fatalf("repos %v", repos)
	}
	joined := strings.Join(bodies, "\n")
	if !strings.Contains(joined, "Refs acme#1") || !strings.Contains(joined, "Refs widget#2") || strings.Contains(joined, "#454") {
		t.Fatalf("bodies %s", joined)
	}
}

func TestPublishRejectsManifestThatIsNotItsDefinition(t *testing.T) {
	setTwoSpecs(t, "pin-a", "pin-b")
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FACTORY_GITHUB_API_BASE", srv.URL)
	t.Setenv("FACTORY_PUBLISH_DRAFT_REPO", "acme/primary")
	dir := t.TempDir()
	cases := []struct {
		name string
		repo string
		ref  string
		want string
	}{
		{"alpha", "", "factory/draft-a-", "publish repo is required"},
		{"alpha", "acme/other", "factory/draft-a-", "publish repo does not match the definition"},
		{"alpha", "acme/primary", "factory/other-", "ref prefix does not match the definition"},
		{"nope", "acme/primary", "factory/draft-a-", "matches no definition"},
		{"", "acme/primary", "factory/draft-a-", "factory name is required"},
	}
	for _, tc := range cases {
		writeLooseManifest(t, dir, tc.name, tc.repo, tc.ref)
		err := PublishFromDir(context.Background(), dir)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: %v", tc.want, err)
		}
	}
	if hits != 0 {
		t.Fatalf("installation lookups %d", hits)
	}
}

func setTwoSpecs(t *testing.T, pinA, pinB string) {
	t.Helper()
	t.Setenv("FACTORY_PRIMARY_NAME", "alpha")
	t.Setenv("SECOND_NAME", "beta")
	t.Setenv("PRIMARY_REPO", "acme/primary")
	t.Setenv("SECOND_REPO", "example/widget")
	t.Setenv("PRIMARY_REF_PREFIX", "factory/draft-a-")
	t.Setenv("SECOND_REF_PREFIX", "factory/draft-b-")
	t.Setenv("PRIMARY_PIN", pinA)
	t.Setenv("SECOND_PIN", pinB)
	t.Setenv("PRIMARY_ISSUE_KEY", "acme#1")
	t.Setenv("SECOND_ISSUE_KEY", "widget#2")
	t.Setenv("PRIMARY_EVIDENCE_PACKAGE", "pkg-a")
	t.Setenv("SECOND_EVIDENCE_PACKAGE", "pkg-b")
	t.Setenv("PRIMARY_EVIDENCE_MUTATION", "pkg-a/note.go")
	t.Setenv("SECOND_EVIDENCE_MUTATION", "pkg-b/note.go")
	t.Setenv("PRIMARY_ROLE_REPO", "acme/primary")
	t.Setenv("SECOND_ROLE_REPO", "example/widget")
}

func writeLooseManifest(t *testing.T, dir, name, repo, ref string) {
	t.Helper()
	manifest := ChainManifest{Name: name, Repo: repo, RefPrefix: ref, Title: "draft"}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pinnedBundle(t *testing.T, rel, body string) (pin, head, src string) {
	t.Helper()
	src = t.TempDir()
	gitCmd(t, src, "init", "-b", "main")
	gitCmd(t, src, "config", "user.email", "factory@example.com")
	gitCmd(t, src, "config", "user.name", "factory")
	if err := os.WriteFile(filepath.Join(src, "README"), []byte("pin\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, src, "add", "README")
	gitCmd(t, src, "commit", "-m", "pin")
	var err error
	pin, err = gitHead(src)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(src, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, src, "add", "--", rel)
	gitCmd(t, src, "commit", "-m", "change")
	head, err = gitHead(src)
	if err != nil {
		t.Fatal(err)
	}
	return pin, head, src
}

func seedBare(t *testing.T, project, repo, src string) {
	t.Helper()
	bare := filepath.Join(project, repo)
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, project, "clone", "--bare", src, bare)
	gitCmd(t, bare, "config", "http.receivepack", "true")
	gitCmd(t, bare, "config", "uploadpack.allowReachableSHA1InWant", "true")
	gitCmd(t, bare, "config", "uploadpack.allowAnySHA1InWant", "true")
}

func placeManifest(t *testing.T, dest, src, head, pin, name, repo, ref, title, pkg, mutation string) {
	t.Helper()
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd(t, src, "bundle", "create", filepath.Join(dest, "head.bundle"), "HEAD")
	raw, err := os.ReadFile(filepath.Join(dest, "head.bundle"))
	if err != nil {
		t.Fatal(err)
	}
	sumBytes := sha256.Sum256(raw)
	sum := hex.EncodeToString(sumBytes[:])
	manifest := ChainManifest{
		Name: name, Repo: repo, RefPrefix: ref, Title: title,
		Pin: pin, Head: head, Parent: pin,
		BundleSHA256: sum, Package: pkg, MutationPath: mutation,
		EvidenceRun: true, SpendCents: 1, CeilingCents: 100,
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "manifest.json"), append(body, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

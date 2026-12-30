package conformance

import (
	"bytes"
	"context"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// ChainManifest is the handoff from the chain job to the publish job.
type ChainManifest struct {
	Pin          string `json:"pin"`
	Head         string `json:"head"`
	Parent       string `json:"parent"`
	BundleSHA256 string `json:"bundleSHA256"`
	Package      string `json:"package"`
	MutationPath string `json:"mutationPath"`
	SpendCents   int64  `json:"spendCents"`
	CeilingCents int64  `json:"ceilingCents"`
	EvidenceRun  bool   `json:"evidenceRun"`
	Repo         string `json:"repo,omitempty"`
	RefPrefix    string `json:"refPrefix,omitempty"`
	Title        string `json:"title,omitempty"`
	Name         string `json:"name,omitempty"`
}

func writeChainArtifact(ctx context.Context, dir, work, head, pin, dsn, evidenceRun, invocationID string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// The driver owns chain-out. A seat uid must not be able to replace the bundle.
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	bundlePath := filepath.Join(dir, "head.bundle")
	cmd := exec.Command("git", "-C", work, "bundle", "create", bundlePath, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("bundle: %s", strings.TrimSpace(string(out)))
	}
	raw, err := os.ReadFile(bundlePath)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	parent, err := gitRev(work, "HEAD^")
	if err != nil {
		return err
	}
	evidenceErr := evidenceRan(ctx, dsn, evidenceRun)
	pkg, err := configuredPackage()
	if err != nil {
		return err
	}
	mutation, err := configuredMutation()
	if err != nil {
		return err
	}
	ceiling, err := scopeCeiling(ctx, dsn, invocationID)
	if err != nil {
		return err
	}
	manifest := ChainManifest{
		Pin: pin, Head: head, Parent: parent, BundleSHA256: hex.EncodeToString(sum[:]),
		Package: pkg, MutationPath: mutation,
		SpendCents: spentCents(ctx, dsn, invocationID), CeilingCents: ceiling,
		EvidenceRun: evidenceErr == nil,
		Repo:        strings.TrimSpace(os.Getenv("FACTORY_PUBLISH_DRAFT_REPO")),
		RefPrefix:   strings.TrimSpace(os.Getenv("FACTORY_REF_PREFIX")),
		Title:       strings.TrimSpace(os.Getenv("FACTORY_PUBLISH_TITLE")),
		Name:        strings.TrimSpace(os.Getenv("FACTORY_PRIMARY_NAME")),
	}
	body, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(body, '\n'), 0o644)
}

// ValidateChainArtifact unbundles the handoff and re-derives the tip, the
// parent, and the changed paths. The parent has to be the pin from the
// workflow or the code constant. The manifest's own parent field is not a
// source for that check. The tip has to be the commit the driver recorded
// as the one the reviewer checked.
func ValidateChainArtifact(dir string) (ChainManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return ChainManifest{}, err
	}
	var manifest ChainManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return ChainManifest{}, err
	}
	if !manifest.EvidenceRun {
		return ChainManifest{}, errors.New("reviewer evidence was not a test execution")
	}
	if manifest.CeilingCents < 1 {
		return ChainManifest{}, errors.New("ceiling is missing")
	}
	if manifest.SpendCents < 0 || manifest.SpendCents > manifest.CeilingCents {
		return ChainManifest{}, errors.New("spend exceeds the ceiling")
	}
	bundle, err := os.ReadFile(filepath.Join(dir, "head.bundle"))
	if err != nil {
		return ChainManifest{}, err
	}
	sum := sha256.Sum256(bundle)
	if hex.EncodeToString(sum[:]) != manifest.BundleSHA256 {
		return ChainManifest{}, errors.New("bundle hash mismatch")
	}
	head, parent, paths, err := deriveBundle(filepath.Join(dir, "head.bundle"))
	if err != nil {
		return ChainManifest{}, err
	}
	if head != manifest.Head || manifest.Head == "" {
		return ChainManifest{}, errors.New("derived head is not the reviewed commit")
	}
	pin, err := readPin()
	if err != nil {
		return ChainManifest{}, err
	}
	if parent != pin || pin == "" {
		return ChainManifest{}, errors.New("bundle parent is not the pin")
	}
	if pinDir := strings.TrimSpace(os.Getenv("FACTORY_PIN_DIR")); pinDir != "" {
		checked, err := gitRev(pinDir, "HEAD")
		if err != nil || checked != parent {
			return ChainManifest{}, errors.New("pin checkout does not match the bundle parent")
		}
	}
	for _, rel := range paths {
		if !pathAllowed(rel) {
			return ChainManifest{}, fmt.Errorf("path outside the allowed set: %s", rel)
		}
	}
	return manifest, nil
}

// deriveBundle imports the bundle and reads the tip, its parent, and the
// paths that differ. Those values come from the commit objects, not from
// the manifest.
func deriveBundle(bundlePath string) (head, parent string, paths []string, err error) {
	work, err := os.MkdirTemp("", "factory-unbundle-")
	if err != nil {
		return "", "", nil, err
	}
	defer func() { _ = os.RemoveAll(work) }()
	run := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + work,
			"GIT_CONFIG_NOSYSTEM=1",
		}
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run("init"); err != nil {
		return "", "", nil, fmt.Errorf("unbundle: %s", out)
	}
	if out, err := run("-c", "protocol.file.allow=always", "fetch", "--update-head-ok", bundlePath, "HEAD:refs/heads/tip"); err != nil {
		return "", "", nil, fmt.Errorf("unbundle: %s", out)
	}
	if out, err := run("checkout", "--detach", "refs/heads/tip"); err != nil {
		return "", "", nil, fmt.Errorf("unbundle: %s", out)
	}
	head, err = run("rev-parse", "HEAD")
	if err != nil || len(head) != 40 {
		return "", "", nil, errors.New("unbundle: missing tip")
	}
	parent, err = run("rev-parse", "HEAD^")
	if err != nil || len(parent) != 40 {
		return "", "", nil, errors.New("bundle parent is not the pin")
	}
	diff, err := run("diff-tree", "-r", "--name-only", "--no-commit-id", "HEAD^", "HEAD")
	if err != nil {
		return "", "", nil, fmt.Errorf("unbundle: %s", diff)
	}
	if diff != "" {
		for _, rel := range strings.Split(diff, "\n") {
			rel = strings.TrimSpace(rel)
			if rel != "" {
				paths = append(paths, rel)
			}
		}
	}
	return head, parent, paths, nil
}

// pathAllowed is the publish allowlist. It is the evidence package from the
// workflow, not the package named in the manifest.
func pathAllowed(rel string) bool {
	raw, err := configuredPackage()
	if err != nil {
		return false
	}
	pkg := path.Clean(raw)
	if pkg == "." || pkg == ".." || strings.HasPrefix(pkg, "../") || path.IsAbs(pkg) {
		return false
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
		return false
	}
	return clean == pkg || strings.HasPrefix(clean, pkg+"/")
}

// PublishFromDir re-verifies the chain artifact and opens one draft.
// It does not start a seat or a harness. The git token is not placed in
// the environment; a 0700 credential helper holds it.
func PublishFromDir(ctx context.Context, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "manifest.json")); err == nil {
		return publishOne(ctx, dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	n := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		sub := filepath.Join(dir, entry.Name())
		if _, err := os.Stat(filepath.Join(sub, "manifest.json")); err != nil {
			continue
		}
		if err := publishOne(ctx, sub); err != nil {
			return err
		}
		n++
	}
	if n == 0 {
		return errors.New("chain artifact is missing")
	}
	return nil
}

// publishSpec is one definition's publish settings, from read-defs.
// The chain artifact does not supply these.
type publishSpec struct {
	Name      string
	Repo      string
	RefPrefix string
	Pin       string
	IssueKey  string
	Package   string
	Mutation  string
	RoleRepo  string
}

func publishSpecs() ([]publishSpec, error) {
	rows := []publishSpec{
		{
			Name: os.Getenv("FACTORY_PRIMARY_NAME"), Repo: os.Getenv("PRIMARY_REPO"),
			RefPrefix: os.Getenv("PRIMARY_REF_PREFIX"), Pin: os.Getenv("PRIMARY_PIN"),
			IssueKey: os.Getenv("PRIMARY_ISSUE_KEY"), Package: os.Getenv("PRIMARY_EVIDENCE_PACKAGE"),
			Mutation: os.Getenv("PRIMARY_EVIDENCE_MUTATION"), RoleRepo: os.Getenv("PRIMARY_ROLE_REPO"),
		},
		{
			Name: os.Getenv("SECOND_NAME"), Repo: os.Getenv("SECOND_REPO"),
			RefPrefix: os.Getenv("SECOND_REF_PREFIX"), Pin: os.Getenv("SECOND_PIN"),
			IssueKey: os.Getenv("SECOND_ISSUE_KEY"), Package: os.Getenv("SECOND_EVIDENCE_PACKAGE"),
			Mutation: os.Getenv("SECOND_EVIDENCE_MUTATION"), RoleRepo: os.Getenv("SECOND_ROLE_REPO"),
		},
	}
	var out []publishSpec
	for _, spec := range rows {
		spec.Name = strings.TrimSpace(spec.Name)
		if spec.Name == "" {
			continue
		}
		out = append(out, spec)
	}
	if len(out) == 0 {
		return nil, errors.New("factory name is required")
	}
	return out, nil
}

func specFor(name string) (publishSpec, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return publishSpec{}, errors.New("factory name is required")
	}
	specs, err := publishSpecs()
	if err != nil {
		return publishSpec{}, err
	}
	for _, spec := range specs {
		if spec.Name == name {
			return spec, nil
		}
	}
	return publishSpec{}, fmt.Errorf("factory %s matches no definition", name)
}

func bindPublishSpec(spec publishSpec) error {
	pairs := [][2]string{
		{"ROLE_PIN", spec.Pin},
		{"FACTORY_EVIDENCE_PACKAGE", spec.Package},
		{"FACTORY_EVIDENCE_MUTATION", spec.Mutation},
		{"FACTORY_PUBLISH_DRAFT_REPO", spec.Repo},
		{"FACTORY_REF_PREFIX", spec.RefPrefix},
		{"FACTORY_ISSUE_KEY", spec.IssueKey},
		{"FACTORY_ROLE_SOURCE_REPO", spec.RoleRepo},
	}
	for _, pair := range pairs {
		if strings.TrimSpace(pair[1]) == "" {
			return fmt.Errorf("%s is required", pair[0])
		}
		if err := os.Setenv(pair[0], strings.TrimSpace(pair[1])); err != nil {
			return err
		}
	}
	return nil
}

func manifestMatchesDefinition(manifest ChainManifest, spec publishSpec) error {
	if strings.TrimSpace(manifest.Repo) == "" {
		return errors.New("publish repo is required")
	}
	if strings.TrimSpace(manifest.Repo) != strings.TrimSpace(spec.Repo) {
		return errors.New("publish repo does not match the definition")
	}
	if strings.TrimSpace(manifest.RefPrefix) == "" {
		return errors.New("ref prefix is required")
	}
	if strings.TrimSpace(manifest.RefPrefix) != strings.TrimSpace(spec.RefPrefix) {
		return errors.New("ref prefix does not match the definition")
	}
	return nil
}

func readManifest(dir string) (ChainManifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return ChainManifest{}, err
	}
	var manifest ChainManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return ChainManifest{}, err
	}
	return manifest, nil
}

func publishOne(ctx context.Context, dir string) error {
	manifest, err := readManifest(dir)
	if err != nil {
		return err
	}
	spec, err := specFor(manifest.Name)
	if err != nil {
		return err
	}
	if err := manifestMatchesDefinition(manifest, spec); err != nil {
		return err
	}
	if err := bindPublishSpec(spec); err != nil {
		return err
	}
	manifest, err = ValidateChainArtifact(dir)
	if err != nil {
		return err
	}
	if strings.TrimSpace(manifest.Title) == "" {
		return errors.New("publish.title is required")
	}
	appID, err := strconv.ParseInt(strings.TrimSpace(os.Getenv("M6_GITHUB_APP_ID")), 10, 64)
	if err != nil || appID <= 0 {
		return errors.New("M6_GITHUB_APP_ID")
	}
	key, err := parseKey(os.Getenv("M6_GITHUB_APP_PRIVATE_KEY"))
	if err != nil {
		return err
	}
	repo, err := activeRepo()
	if err != nil {
		return err
	}
	inst, status, _, _, _, instErr := installationDoc(ctx, appID, key, repo)
	if instErr != nil || status != http.StatusOK {
		return fmt.Errorf("installation HTTP %d", status)
	}
	tok, err := mintWriteToken(ctx, key, appID, inst)
	if err != nil {
		return err
	}
	helper, err := writeCredentialHelper(tok.Value)
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(helper) }()
	pinDir, err := os.MkdirTemp("", "factory-pin-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(pinDir) }()
	// The publish token can read. The pin fetch uses the same helper as the push.
	pin, err := readPin()
	if err != nil {
		return err
	}
	if err := fetchPinWithHelper(ctx, pinDir, pin, helper); err != nil {
		return err
	}
	return pushDraft(ctx, dir, manifest, tok.Value, helper, spec.IssueKey)
}

func mintWriteToken(ctx context.Context, key *rsa.PrivateKey, appID, inst int64) (mintedToken, error) {
	noteQueueMint()
	repo, err := activeRepo()
	if err != nil {
		return mintedToken{}, err
	}
	body := []byte(fmt.Sprintf(`{"repositories":[%q],"permissions":{"contents":"write","metadata":"read","pull_requests":"write"}}`, repoName(repo)))
	return mintInstallationToken(ctx, key, appID, inst, body)
}

func mintPinReadToken(ctx context.Context, key *rsa.PrivateKey, appID, inst int64) (mintedToken, error) {
	repo, err := roleRepo()
	if err != nil {
		return mintedToken{}, err
	}
	body := []byte(fmt.Sprintf(`{"repositories":[%q],"permissions":{"contents":"read"}}`, repoName(repo)))
	return mintInstallationToken(ctx, key, appID, inst, body)
}

func mintInstallationToken(ctx context.Context, key *rsa.PrivateKey, appID, inst int64, body []byte) (mintedToken, error) {
	jwt, err := appJWT(appID, key)
	if err != nil {
		return mintedToken{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, githubBase()+"/app/installations/"+strconv.FormatInt(inst, 10)+"/access_tokens", bytes.NewReader(body))
	if err != nil {
		return mintedToken{}, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return mintedToken{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var doc struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&doc); err != nil {
		return mintedToken{}, err
	}
	if (res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK) || doc.Token == "" {
		return mintedToken{}, fmt.Errorf("token HTTP %d", res.StatusCode)
	}
	return mintedToken{Value: doc.Token}, nil
}

func writeCredentialHelper(token string) (string, error) {
	helper, err := os.CreateTemp("", "git-cred-")
	if err != nil {
		return "", err
	}
	helperPath := helper.Name()
	// git runs `credential.helper=!path` as `sh -c 'path get'`. The file needs
	// the execute bit or that shell returns "Permission denied".
	script := "#!/bin/sh\ncase \"$1\" in\nget)\nprintf '%s\\n' 'username=x-access-token' 'password=" + token + "'\n;;\nesac\n"
	if _, err := helper.WriteString(script); err != nil {
		_ = helper.Close()
		return "", err
	}
	if err := helper.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(helperPath, 0o700); err != nil {
		return "", err
	}
	return helperPath, nil
}

func pushDraft(ctx context.Context, dir string, manifest ChainManifest, token, helperPath, issueKey string) error {
	work, err := os.MkdirTemp("", "factory-publish-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(work) }()
	git := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = work
		cmd.Env = []string{
			"PATH=" + os.Getenv("PATH"),
			"HOME=" + work,
			"GIT_CONFIG_NOSYSTEM=1",
			"GIT_TERMINAL_PROMPT=0",
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := git("init"); err != nil {
		return err
	}
	if err := git("-c", "credential.helper=", "bundle", "unbundle", filepath.Join(dir, "head.bundle")); err != nil {
		return err
	}
	repo, err := activeRepo()
	if err != nil {
		return err
	}
	prefix, err := activeRefPrefix()
	if err != nil {
		return err
	}
	remote := "https://github.com/" + repo + ".git"
	if githubBase() != "https://api.github.com" {
		remote = strings.TrimRight(githubBase(), "/") + "/" + repo + ".git"
	}
	ref := "refs/heads/" + prefix + "artifact"
	if err := git(credentialGitArgs(helperPath, "push", remote, manifest.Head+":"+ref)...); err != nil {
		return err
	}
	issueKey = strings.TrimSpace(issueKey)
	if issueKey == "" {
		return errors.New("publish.issueKey is required")
	}
	payload, _ := json.Marshal(map[string]any{
		"title": manifest.Title,
		"head":  prefix + "artifact",
		"base":  "main",
		"draft": true,
		"body":  "Head " + manifest.Head + "\nPin " + manifest.Pin + "\nRefs " + issueKey + "\nDraft by Factory; human review required; Factory will not merge.\n",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, githubBase()+"/repos/"+repo+"/pulls", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusCreated && res.StatusCode != http.StatusOK {
		return fmt.Errorf("pull HTTP %d %s", res.StatusCode, publishErrorBody(raw))
	}
	return requireDraftCreate(raw, manifest.Head)
}

func publishErrorBody(raw []byte) string {
	msg := strings.TrimSpace(string(raw))
	if len(msg) > 200 {
		msg = msg[:200]
	}
	return msg
}

// requireDraftCreate fails a create response that is not a draft or whose
// head SHA is not the reviewed commit. The publisher does not merge, mark
// ready, label, or review.
func requireDraftCreate(body []byte, wantHead string) error {
	var doc struct {
		Draft bool `json:"draft"`
		Head  struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := json.Unmarshal(body, &doc); err != nil || !doc.Draft {
		return errors.New("pull response is not a draft")
	}
	if wantHead == "" || !strings.EqualFold(doc.Head.SHA, wantHead) {
		return errors.New("pull head sha mismatch")
	}
	return nil
}

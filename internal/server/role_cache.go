package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	ghclient "github.com/polds/factory/internal/forge/github"
)

type rolePinsFile struct {
	Commit string `json:"commit"`
}

// prefetchRoleCache fills the per-factory cache from role-pins.json when the
// definition directory names a commit. A miss is left for attest to retry.
func (s *Server) prefetchRoleCache(ctx context.Context, factoryID, dir string) {
	commit := rolePinsCommit(dir)
	if factoryID == "" || !commitHex40(commit) {
		return
	}
	if err := s.fillRoleCache(ctx, factoryID, commit); err != nil {
		s.logRoleCacheFill(factoryID, commit, err)
	}
}

func rolePinsCommit(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, "role-pins.json"))
	if err != nil {
		return ""
	}
	var pins rolePinsFile
	if err := json.Unmarshal(raw, &pins); err != nil {
		return ""
	}
	return strings.TrimSpace(pins.Commit)
}

// fillRoleCache clones the factory role repo at commit and records the checkout.
// The attest compare still reads only that directory and does not fetch.
func (s *Server) fillRoleCache(ctx context.Context, factoryID, commit string) error {
	if factoryID == "" || !commitHex40(commit) {
		return errors.New("attest: absent object")
	}
	if roleCacheDir(factoryID, commit) != "" {
		return nil
	}
	if s.cfg.RoleGitCloner == nil && s.integ.githubApp == nil {
		return errors.New("attest: absent object")
	}
	snap, err := s.snapshotFor(ctx, factoryID)
	if err != nil {
		return err
	}
	if snap.tree == nil || snap.tree.Factory.RoleSource == nil {
		return errors.New("attest: roleSource: absent object")
	}
	src := snap.tree.Factory.RoleSource.Repo
	if src.Owner == "" || src.Name == "" {
		return errors.New("attest: roleSource: absent object")
	}
	dest, err := os.MkdirTemp("", "factory-role-")
	if err != nil {
		return err
	}
	url := roleCloneURL(s.cfg.GitHubAPIBase, src.Owner, src.Name)
	token, err := s.roleReadToken(ctx, src.Owner+"/"+src.Name)
	if err != nil {
		_ = os.RemoveAll(dest)
		return err
	}
	sha, err := s.cloneRoleCommit(ctx, url, commit, dest, token)
	if err != nil {
		_ = os.RemoveAll(dest)
		return err
	}
	if !strings.EqualFold(sha, commit) {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("attest: %s: not a commit", commit)
	}
	s.PutRoleCache(factoryID, commit, dest)
	return nil
}

func (s *Server) logRoleCacheFill(factoryID, commit string, err error) {
	if s.log == nil || err == nil {
		return
	}
	s.log.Warn("role cache fill", "factory_id", factoryID, "commit", commit, "err", err)
}

func (s *Server) roleReadToken(ctx context.Context, repo string) (string, error) {
	if s.integ.githubApp == nil {
		return "", nil
	}
	id, err := s.integ.githubApp.InstallationByRepo(ctx, repo)
	if err != nil {
		return "", err
	}
	tok, err := s.integ.githubApp.InstallationToken(ctx, id, []string{repo}, ghclient.ReadPermissions())
	if err != nil {
		return "", err
	}
	if tok.Value() == "" {
		return "", errors.New("server: github token: empty installation token")
	}
	return tok.Value(), nil
}

func (s *Server) cloneRoleCommit(ctx context.Context, url, ref, dest, token string) (string, error) {
	if s.cfg.RoleGitCloner != nil {
		return s.cfg.RoleGitCloner.Clone(ctx, url, ref, dest)
	}
	return cloneRoleGit(ctx, url, ref, dest, token)
}

func roleCloneURL(apiBase, owner, name string) string {
	host := "github.com"
	base := strings.TrimSpace(apiBase)
	if base != "" {
		base = strings.TrimPrefix(base, "https://")
		base = strings.TrimPrefix(base, "http://")
		base = strings.TrimPrefix(base, "api.")
		if i := strings.IndexByte(base, '/'); i >= 0 {
			base = base[:i]
		}
		if base != "" {
			host = base
		}
	}
	return "https://" + host + "/" + owner + "/" + name + ".git"
}

func cloneRoleGit(ctx context.Context, url, ref, dest, token string) (string, error) {
	header := ""
	if token != "" {
		built, err := GitHTTPAuthHeader(token)
		if err != nil {
			return "", err
		}
		header = built
	}
	if _, err := GitExecHeader(ctx, dest, header, url, "init", "-b", "main"); err != nil {
		return "", err
	}
	if _, err := GitExecHeader(ctx, dest, header, url, "fetch", "--depth", "1", url, ref); err != nil {
		return "", err
	}
	if _, err := GitExecHeader(ctx, dest, header, url, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return "", err
	}
	out, err := GitExecHeader(ctx, dest, header, url, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", errors.New("role clone returned an empty sha")
	}
	return sha, nil
}

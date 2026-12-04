package server

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/polds/factory/internal/definition"
	"github.com/polds/factory/internal/defsync"
	"github.com/polds/factory/internal/harness"
	"github.com/polds/factory/internal/inference"
	"github.com/polds/factory/internal/store"
)

var userinfoRe = regexp.MustCompile(`://[^/\s]*@`)

// pollWake is one factory poller's wake signal. The supervisor fans a
// single process wake out so pollers do not compete for one channel.
type pollWake chan struct{}

func (w pollWake) Wake() <-chan struct{} { return w }

// defsyncLoop runs one poller per git-backed factory. The source is the
// stored row. A missing list is not filled from the process environment.
func (s *Server) defsyncLoop() {
	defer s.wg.Done()
	interval := s.cfg.DefinitionGitInterval
	if interval <= 0 {
		interval = time.Minute
	}
	type pollState struct {
		cancel context.CancelFunc
		wake   pollWake
		sig    string
		gen    uint64
	}
	var gen uint64
	var mu sync.Mutex
	running := map[string]pollState{}
	var children sync.WaitGroup
	stopAll := func() {
		mu.Lock()
		for id, state := range running {
			state.cancel()
			delete(running, id)
		}
		mu.Unlock()
	}
	defer func() {
		stopAll()
		children.Wait()
	}()
	start := func() {
		if s.ctx.Err() != nil || s.store == nil {
			return
		}
		// Only the leader polls, so two replicas do not apply one commit twice.
		if !s.isLeader(s.ctx) {
			stopAll()
			return
		}
		rows, err := s.store.ListGitSources(s.ctx)
		if err != nil {
			s.log.Error("definition sources", "err", s.redact(err.Error()))
			return
		}
		want := map[string]store.GitSource{}
		for _, row := range rows {
			if strings.TrimSpace(row.Source.GitURL) == "" {
				continue
			}
			want[row.FactoryID] = row
		}
		mu.Lock()
		for id, state := range running {
			row, ok := want[id]
			if !ok || sourceSig(row.Source) != state.sig {
				state.cancel()
				delete(running, id)
			}
		}
		mu.Unlock()
		for _, row := range want {
			sig := sourceSig(row.Source)
			mu.Lock()
			if _, exists := running[row.FactoryID]; exists {
				mu.Unlock()
				continue
			}
			pctx, cancel := context.WithCancel(s.ctx)
			wake := make(pollWake, 1)
			gen++
			mine := gen
			running[row.FactoryID] = pollState{cancel: cancel, wake: wake, sig: sig, gen: mine}
			mu.Unlock()
			children.Add(1)
			go func(row store.GitSource, wake pollWake, pctx context.Context, mine uint64) {
				defer children.Done()
				s.runFactoryPoller(pctx, row, interval, wake)
				mu.Lock()
				if state, ok := running[row.FactoryID]; ok && state.gen == mine {
					delete(running, row.FactoryID)
				}
				mu.Unlock()
			}(row, wake, pctx, mine)
		}
	}
	poke := func() {
		start()
		mu.Lock()
		defer mu.Unlock()
		for _, state := range running {
			select {
			case state.wake <- struct{}{}:
			default:
			}
		}
	}
	poke()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	var wake <-chan struct{}
	if s.integ.defWake != nil {
		wake = s.integ.defWake.Wake()
	}
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			start()
		case _, ok := <-wake:
			if !ok {
				wake = nil
				continue
			}
			poke()
		}
	}
}

func (s *Server) runFactoryPoller(ctx context.Context, row store.GitSource, interval time.Duration, wake pollWake) {
	cloner := s.cfg.DefinitionGitCloner
	if cloner == nil {
		cloner = gitCloner{}
	}
	parent := filepath.Dir(s.cfg.DefinitionPath)
	dest := filepath.Join(parent, ".defsync-"+row.FactoryID)
	// The poller captures the stored source. It does not read DefinitionGitURL.
	src := defsync.Source{
		URL:           row.Source.GitURL,
		Ref:           row.Source.GitRef,
		Subdir:        row.Source.GitSubdir,
		ProductionRef: row.Source.ProductionRef,
	}
	p := &defsync.Poller{
		Interval: interval,
		Source:   src,
		Dest:     dest,
		Cloner:   cloner,
		Wake:     wake,
		Handler: func(sha string, changed bool, diags []definition.Diagnostic, err error) {
			s.onFactorySync(row.FactoryID, row.Name, row.Source, dest, sha, changed, diags, err)
		},
	}
	if err := p.Run(ctx); err != nil && s.ctx.Err() == nil && ctx.Err() == nil {
		s.log.Error("definition sync stopped", "factory", row.Name, "err", s.redact(err.Error()))
	}
}

func sourceSig(src store.DefinitionSource) string {
	return src.Kind + "\n" + src.GitURL + "\n" + src.GitRef + "\n" + src.GitSubdir + "\n" + src.ProductionRef
}

func sourceSame(a, b store.DefinitionSource) bool {
	return a.Kind == b.Kind && a.GitURL == b.GitURL && a.GitRef == b.GitRef && a.GitSubdir == b.GitSubdir && a.ProductionRef == b.ProductionRef
}

func (s *Server) onDefinitionSync(sha string, changed bool, diags []definition.Diagnostic, err error) {
	s.onFactorySync("", "", store.DefinitionSource{}, "", sha, changed, diags, err)
}

func (s *Server) onFactorySync(factoryID, factoryName string, src store.DefinitionSource, dest, sha string, changed bool, diags []definition.Diagnostic, err error) {
	if err != nil {
		s.log.Error("definition sync", "factory", factoryName, "err", s.redact(err.Error()))
		return
	}
	if !changed {
		if len(errorTexts(diags)) > 0 {
			s.log.Warn("definition sync kept last good", "factory", factoryName, "sha", sha)
		}
		return
	}
	if factoryName != "" {
		tree, loadDiags, loadErr := loadTree(dest)
		if loadErr != nil || tree == nil || len(errorTexts(loadDiags)) > 0 || tree.Factory.Name != factoryName {
			s.log.Error("definition sync apply skipped", "factory", factoryName, "sha", sha)
			return
		}
	}
	if dest == "" {
		dest = s.cfg.DefinitionPath
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Second)
	defer cancel()
	// A poller that outlived a delete or a source change must not write
	// its tree onto the factory that now owns the name.
	if factoryID != "" {
		current, readErr := s.store.ReadAppliedSnapshot(ctx, factoryID)
		if readErr != nil || current.FactoryID != factoryID || current.Name != factoryName || !sourceSame(current.Source, src) {
			s.log.Error("definition sync apply skipped", "factory", factoryName, "sha", sha)
			return
		}
	}
	opt := applyOptions{gitSHA: sha}
	if src.Kind != "" {
		copied := src
		opt.explicit = &copied
	}
	ctx = withApplyOptions(ctx, opt)
	if err := s.publishDirectory(ctx, dest); err != nil {
		if errors.Is(err, errDefinitionRejected) {
			s.log.Error("definition sync apply skipped", "factory", factoryName, "sha", sha)
			return
		}
		s.log.Error("definition sync apply", "factory", factoryName, "sha", sha, "err", s.redact(err.Error()))
		return
	}
	s.log.Info("definition sync applied", "factory", factoryName, "sha", sha)
}

func (s *Server) redact(text string) string {
	secretVals := []string{
		s.cfg.InferenceAPIKey,
		s.cfg.APIKey,
		s.cfg.WorkerAPIKey,
		s.cfg.DatabaseURL,
		s.cfg.GitHubWebhookSecret,
		s.cfg.SlackBotToken,
		s.cfg.SlackSigningSecret,
		s.cfg.LinearAPIKey,
		s.cfg.LinearWebhookSecret,
		s.cfg.S3.SecretKey,
		s.cfg.S3.AccessKey,
	}
	for _, value := range s.cfg.Secrets {
		secretVals = append(secretVals, value)
	}
	for _, value := range s.cfg.BootstrapSecrets {
		secretVals = append(secretVals, value)
	}
	secretVals = append(secretVals, s.secretRedactor().Needles()...)
	secretVals = append(secretVals, inference.Values(s.cfg.InferenceExtraHeaders)...)
	needles := harness.RedactionNeedles(secretVals)
	sort.Slice(needles, func(i, j int) bool { return len(needles[i]) > len(needles[j]) })
	for _, value := range needles {
		text = strings.ReplaceAll(text, value, "[REDACTED]")
	}
	return userinfoRe.ReplaceAllString(text, "://")
}

// gitCloner fetches one ref into an empty directory and returns HEAD.
type gitCloner struct{}

func (gitCloner) Clone(ctx context.Context, url, ref, dest string) (string, error) {
	if err := git(ctx, dest, "init", "-b", "main"); err != nil {
		return "", err
	}
	if err := git(ctx, dest, "fetch", "--depth", "1", url, ref); err != nil {
		return "", err
	}
	if err := git(ctx, dest, "checkout", "--detach", "FETCH_HEAD"); err != nil {
		return "", err
	}
	out, err := gitOutput(ctx, dest, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(out)
	if sha == "" {
		return "", errors.New("defsync: clone returned an empty sha")
	}
	return sha, nil
}

func git(ctx context.Context, dir string, args ...string) error {
	_, err := gitOutput(ctx, dir, args...)
	return err
}

func gitOutput(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		text := strings.TrimSpace(string(out))
		if text == "" {
			return "", err
		}
		return "", fmt.Errorf("%s: %w", text, err)
	}
	return string(out), nil
}

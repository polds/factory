package server

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// emptyLease is a create-only --force-with-lease whose expect value is empty.
var emptyLease = regexp.MustCompile(`--force-with-lease=refs/heads/[^:\s]+:(?:\s|$)`)

func TestPushCreateRejectsExistingRef(t *testing.T) {
	g, cleanup, remote, base, next := pushCreateFixture(t)
	defer cleanup()
	const ref = "factory/draft-deadbee1"
	gitServer(t, g.dir, "push", remote, base+":refs/heads/"+ref)
	if err := g.pushCreate(next, ref); err == nil {
		t.Fatal("create-only push updated an existing ref")
	}
	if got := remoteHead(t, remote, ref); got != base {
		t.Fatalf("ref moved from %s to %s", base, got)
	}
}

func TestPushCreateRejectsRefCreatedAfterListing(t *testing.T) {
	g, cleanup, remote, base, next := pushCreateFixture(t)
	defer cleanup()
	const ref = "factory/draft-cafebab1"
	heads, err := g.listRemote("factory/draft-")
	if err != nil {
		t.Fatal(err)
	}
	if len(heads.refs) != 0 {
		t.Fatalf("listing saw %v", heads.refs)
	}
	gitServer(t, g.dir, "push", remote, base+":refs/heads/"+ref)
	if err := g.pushCreate(next, ref); err == nil {
		t.Fatal("push updated a ref created after ls-remote")
	}
	if got := remoteHead(t, remote, ref); got != base {
		t.Fatalf("ref moved from %s to %s", base, got)
	}
}

func TestPushCreateRejectsLeaseInjection(t *testing.T) {
	g, cleanup, remote, base, next := pushCreateFixture(t)
	defer cleanup()
	const ref = "factory/draft-deadbee1"
	cases := []struct {
		name string
		sha  string
		ref  string
	}{
		{name: "colon", sha: next, ref: ref + ":" + base},
		{name: "plus", sha: next, ref: "+" + ref},
		{name: "dash", sha: next, ref: "-" + ref},
		{name: "space", sha: next, ref: "factory/draft-dead bee1"},
		{name: "newline", sha: next, ref: ref + "\n"},
		{name: "sha", sha: "not-a-sha", ref: ref},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := g.pushCreate(tc.sha, tc.ref)
			if err == nil || err.Error() != "git push ref" {
				t.Fatalf("err %v", err)
			}
		})
	}
	if got := strings.TrimSpace(gitServer(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads")); got != "refs/heads/main" {
		t.Fatalf("refs %s", got)
	}
}

func TestPushCreateRejectsSameSHA(t *testing.T) {
	g, cleanup, remote, _, next := pushCreateFixture(t)
	defer cleanup()
	const ref = "factory/draft-samesha1"
	gitServer(t, g.dir, "push", remote, next+":refs/heads/"+ref)
	if err := g.pushCreate(next, ref); err == nil {
		t.Fatal("push of the existing sha succeeded")
	}
	if got := remoteHead(t, remote, ref); got != next {
		t.Fatalf("ref %s want %s", got, next)
	}
}

func TestPushCreateWhenRefAbsent(t *testing.T) {
	g, cleanup, remote, _, next := pushCreateFixture(t)
	defer cleanup()
	const ref = "factory/draft-newref01"
	if err := g.pushCreate(next, ref); err != nil {
		t.Fatal(err)
	}
	if got := remoteHead(t, remote, ref); got != next {
		t.Fatalf("ref %s want %s", got, next)
	}
}

func pushCreateFixture(t *testing.T) (draftGit, func(), string, string, string) {
	t.Helper()
	src := t.TempDir()
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitServer(t, src, "init", "-b", "main")
	gitServer(t, src, "config", "user.email", "t@example.com")
	gitServer(t, src, "config", "user.name", "t")
	gitServer(t, src, "commit", "--allow-empty", "-m", "base")
	base := strings.TrimSpace(gitServer(t, src, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(src, "f"), []byte("next\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitServer(t, src, "add", "f")
	gitServer(t, src, "commit", "-m", "next")
	next := strings.TrimSpace(gitServer(t, src, "rev-parse", "HEAD"))
	gitServer(t, src, "merge-base", "--is-ancestor", base, next)
	gitServer(t, src, "init", "--bare", "-b", "main", remote)
	gitServer(t, src, "push", remote, base+":refs/heads/main")
	g, cleanup, err := openDraftGit(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	g.remote = remote
	return g, cleanup, remote, base, next
}

func TestPushArgsForce(t *testing.T) {
	const lease = "--force-with-lease=refs/heads/factory/draft-deadbee1:"
	ok := "-c core.hooksPath=/tmp push " + lease + " /remote abcdefabcdefabcdefabcdefabcdefabcdefabcd:refs/heads/factory/draft-deadbee1\n"
	if pushArgsForce(ok) || !createOnlyPushLogged(ok) {
		t.Fatal("empty lease was treated as a force push")
	}
	if !pushArgsForce("push --force /remote abc:refs/heads/factory/draft-deadbee1\n") {
		t.Fatal("force flag was allowed")
	}
	if !pushArgsForce("push --force-with-lease=refs/heads/factory/draft-deadbee1:abc /remote abc:refs/heads/factory/draft-deadbee1\n") {
		t.Fatal("non-empty lease was allowed")
	}
	if !pushArgsForce("push " + lease + " /remote +abc:refs/heads/factory/draft-deadbee1\n") {
		t.Fatal("plus refspec was allowed")
	}
}

func pushArgsForce(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(emptyLease.ReplaceAllString(line, ""), "--force") {
			return true
		}
		for _, field := range strings.Fields(line) {
			if strings.HasPrefix(field, "+") && strings.Contains(field, "refs/heads/") {
				return true
			}
		}
	}
	return false
}

func createOnlyPushLogged(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.Contains(line, " push ") && emptyLease.MatchString(line) {
			return true
		}
	}
	return false
}

func remoteHead(t *testing.T, remote, ref string) string {
	t.Helper()
	return strings.TrimSpace(gitServer(t, remote, "rev-parse", "refs/heads/"+ref))
}

package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

// Hold a disposable native Git operation at a known point until the other
// client has reached the relay lock. The fixture times out independently.
func gateScript(t *testing.T, r relayFixture, path, tail string) (string, func()) {
	t.Helper()
	ready := filepath.Join(r.root, "gate-ready")
	release := filepath.Join(r.root, "gate-release")
	t.Setenv("RELAY_TEST_GATE_READY", ready)
	t.Setenv("RELAY_TEST_GATE_RELEASE", release)
	script := `#!/bin/sh
set -eu
: > "$RELAY_TEST_GATE_READY"
i=0
while [ ! -e "$RELAY_TEST_GATE_RELEASE" ]; do
    [ "$i" -lt 450 ] || exit 1
    i=$((i+1))
    sleep 0.1
done
` + tail + "\n"
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return ready, func() {
		if err := os.WriteFile(release, nil, 0600); err != nil {
			t.Error(err)
		}
	}
}

// Read diagnostics from an operation while it runs, without assuming a
// particular scheduling delay or sharing an in-memory buffer with Git.
type fixtureOperation struct {
	log  string
	done chan struct{}
	err  error
}

func startFixtureOperation(t *testing.T, r relayFixture, cmd *relayCommand) *fixtureOperation {
	t.Helper()
	log, err := os.CreateTemp(r.root, "operation-*.log")
	if err != nil {
		t.Fatal(err)
	}
	op := &fixtureOperation{log: log.Name(), done: make(chan struct{})}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		log.Close()
		t.Fatal(err)
	}
	log.Close()
	go func() {
		op.err = cmd.Wait()
		close(op.done)
	}()
	t.Cleanup(func() { <-op.done })
	return op
}

func (op *fixtureOperation) output(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(op.log)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (op *fixtureOperation) waitFor(t *testing.T, ctx context.Context, description string, ready func() bool) {
	t.Helper()
	for {
		if ready() {
			return
		}
		select {
		case <-op.done:
			t.Fatalf("operation ended before %s: %v: %s", description, op.err, op.output(t))
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s: %s", description, op.output(t))
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (op *fixtureOperation) wait(t *testing.T, ctx context.Context) {
	t.Helper()
	select {
	case <-op.done:
		if op.err != nil {
			t.Fatalf("Git operation failed: %v: %s", op.err, op.output(t))
		}
	case <-ctx.Done():
		t.Fatalf("Git operation timed out: %s", op.output(t))
	}
}

func TestRefreshUsesResolvedAddressAfterRewriteChanges(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	original := filepath.Join(r.root, "original=upstream.git")
	if err := os.Rename(r.upstream, original); err != nil {
		t.Fatal(err)
	}
	r.upstream = original
	r.run(r.project, "remote", "set-url", "origin", original)
	r.relaunch(ModeHold, false, PushAllow{})
	originalTip := r.advance(original, "main", "history from the resolved address")
	replacementTip := r.advance(r.fork, "main", "history from the replacement address")
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	global := filepath.Join(r.root, "changed-gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	up, err := newUpstream(ctx, m, r.state.hooksPath(), mirror, "origin", os.Environ())
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := up.effectiveURL(ctx, false)
	if err != nil || resolved != original {
		t.Fatalf("expected original address, got %q: %v", resolved, err)
	}
	address, _, err := r.state.bindMirror(ctx, m, up, resolved, "")
	if err != nil {
		t.Fatal(err)
	}
	r.run(r.root, "config", "--file", global, "url."+r.fork+".insteadOf", original)
	if got, err := up.effectiveURL(ctx, false); err != nil || got != r.fork {
		t.Fatalf("fixture did not change the effective address: %q, %v", got, err)
	}
	if err := up.refresh(ctx, mirror, resolved, true); err != nil {
		t.Fatal(err)
	}
	if err := recordMirrorView(ctx, r.git, mirror, address); err != nil {
		t.Fatal(err)
	}
	view, err := readMirrorView(mirror)
	if err != nil || view == nil || view.Address != address.id ||
		len(view.Tips) != 1 || view.Tips[0] != originalTip {
		t.Fatalf("view for original tip %s contains the wrong history (replacement tip %s): %+v, %v", originalTip, replacementTip, view, err)
	}
}

func TestConcurrentRelayPushAndFetch(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "checkout", "-q", "-b", "work")
	r.write(clone, "tracked", "published work")
	r.sandbox(clone, "commit", "-qam", "work")
	tip := r.sandbox(clone, "rev-parse", "HEAD")
	main := r.advance(r.upstream, "main", "new upstream work")

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	ready, release := gateScript(t, r, filepath.Join(r.upstream, "hooks", "pre-receive"), "exit 0")
	defer release()
	push := startFixtureOperation(t, r, gitCommand(ctx, r.git, clone, "ext", "push", "origin", "work"))
	push.waitFor(t, ctx, "destination hook", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	// A negotiated check must finish before the real push releases the
	// mirror operation lock at its destination.
	checkCtx, finishCheck := context.WithTimeout(ctx, 5*time.Second)
	defer finishCheck()
	output, err := r.tryContext(checkCtx, clone, "-c", "push.negotiate=true", "push", "jailbox-check", "HEAD")
	if err != nil || !strings.Contains(output, "pushed commits only") {
		t.Fatalf("check waited for or failed during a real push: %v: %s", err, output)
	}
	// Use a separate destination ref for the fetch to avoid testing native
	// client ref-file contention instead of the relay's shared mirror.
	fetch := startFixtureOperation(t, r, gitCommand(ctx, r.git, clone, "ext", "fetch", "--no-write-fetch-head", "--refmap=", "origin",
		"refs/heads/work:refs/heads/fetched-work", "refs/heads/main:refs/heads/fetched-main"))
	fetch.waitFor(t, ctx, "mirror lock wait", func() bool {
		return strings.Contains(fetch.output(t), "waiting for another Git operation on host remote origin")
	})
	release()
	push.wait(t, ctx)
	fetch.wait(t, ctx)
	if r.upstreamRef(r.upstream, "refs/heads/work") != tip ||
		r.sandbox(clone, "rev-parse", "refs/heads/fetched-work") != tip ||
		r.sandbox(clone, "rev-parse", "refs/heads/fetched-main") != main {
		t.Fatal("concurrent operations did not publish and fetch the expected tips")
	}
	mirror, err := r.state.CachePath(MirrorCache, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if r.run(mirror, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", "refs/tags/") !=
		r.run(r.upstream, "for-each-ref", "--format=%(refname) %(objectname)", "refs/heads/", "refs/tags/") {
		t.Fatal("mirror refs diverged from upstream after overlapping transfers")
	}
	r.expectHostUnchanged()
}

func TestConcurrentHostReviewFetches(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	installReviewHelper(t, r)
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeSSH(t, r.root, r.git, clone)
	t.Setenv("RELAY_TEST_GATE_GIT", r.git)
	t.Setenv("RELAY_TEST_GATE_CLONE", clone)
	r.sandbox(clone, "checkout", "-q", "-b", "work")
	r.write(clone, "tracked", "review work")
	r.sandbox(clone, "commit", "-qam", "work")
	tip := r.sandbox(clone, "rev-parse", "HEAD")

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	ready, release := gateScript(t, r, filepath.Join(r.root, "fake-ssh-bin", "ssh"),
		`exec "$RELAY_TEST_GATE_GIT" upload-pack "$RELAY_TEST_GATE_CLONE"`)
	defer release()
	fetch := func(destination string) *fixtureOperation {
		return startFixtureOperation(t, r, gitCommand(ctx, r.git, r.project, "jailbox",
			"fetch", "--no-write-fetch-head", "--refmap=", "jailbox", "refs/heads/work:"+destination))
	}
	first := fetch("refs/remotes/jailbox/first")
	first.waitFor(t, ctx, "first review refresh", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})
	second := fetch("refs/remotes/jailbox/second")
	second.waitFor(t, ctx, "review lock wait", func() bool {
		return strings.Contains(second.output(t), "waiting for an active Git review fetch")
	})
	release()
	first.wait(t, ctx)
	second.wait(t, ctx)
	for _, name := range []string{"first", "second"} {
		if r.run(r.project, "rev-parse", "refs/remotes/jailbox/"+name) != tip {
			t.Fatalf("review fetch %s did not receive the checked tip", name)
		}
	}
	served, err := r.state.CachePath(ServedCache, "")
	if err != nil {
		t.Fatal(err)
	}
	if r.run(served, "rev-parse", "refs/heads/work") != tip || r.run(r.project, "rev-parse", "HEAD") != r.base {
		t.Fatal("overlapping review fetches did not preserve checked history and the host branch")
	}
}

func TestFailedUpstreamRefreshRefusesTransfers(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "-q", "origin")
	main := r.advance(r.upstream, "main", "new upstream work")
	// Fail the native fetch against an unavailable (previously populated)
	// destination. Keep the existing mirror and the client's old tracking ref.
	offline := r.upstream + ".offline"
	if err := os.Rename(r.upstream, offline); err != nil {
		t.Fatal(err)
	}
	output, err := r.try(clone, "fetch", "origin")
	r.expectRefused(output, err, "could not fetch from host remote origin")
	output, err = r.try(clone, "push", "origin", "HEAD:refs/heads/failed-refresh")
	r.expectRefused(output, err, "could not fetch from host remote origin")
	if r.sandbox(clone, "rev-parse", "refs/remotes/origin/main") != r.base ||
		r.upstreamRef(offline, "refs/heads/failed-refresh") != "" {
		t.Fatal("failed refresh changed the client or destination")
	}
	if err := os.Rename(offline, r.upstream); err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "fetch", "-q", "origin")
	if r.sandbox(clone, "rev-parse", "refs/remotes/origin/main") != main {
		t.Fatal("fetch did not recover after restoring the destination")
	}
	r.expectHostUnchanged()
}

func TestFailedDefaultBranchRefreshOnlyBlocksFetch(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	// A test-only wrapper fails the HEAD lookup after the real
	// fetch succeeds. This distinguishes an incomplete refresh from an
	// unavailable destination, without changing the production transport.
	marker := filepath.Join(r.root, "fail-head-lookup")
	t.Setenv("RELAY_TEST_HEAD_FAILURE", marker)
	t.Setenv("RELAY_TEST_NATIVE_GIT", r.git)
	wrapper := filepath.Join(r.root, "fixture-git")
	script := `#!/bin/sh
for arg do
    if [ "$arg" = ls-remote ] && [ -e "$RELAY_TEST_HEAD_FAILURE" ]; then
        exit 1
    fi
done
exec "$RELAY_TEST_NATIVE_GIT" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	r.git = wrapper
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	main := r.advance(r.upstream, "main", "new upstream work")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	output, err := r.try(clone, "fetch", "origin")
	r.expectRefused(output, err, "could not list host remote origin")
	r.sandbox(clone, "push", "origin", "HEAD:refs/heads/incomplete-refresh")
	mirror, err := r.state.CachePath(MirrorCache, "origin")
	if err != nil {
		t.Fatal(err)
	}
	if r.run(mirror, "rev-parse", "refs/heads/main") != main {
		t.Fatal("fixture did not reach the successful first part of refresh")
	}
	if r.sandbox(clone, "rev-parse", "refs/remotes/origin/main") != r.base ||
		r.upstreamRef(r.upstream, "refs/heads/incomplete-refresh") != r.base {
		t.Fatal("HEAD inspection failure should block only fetch")
	}
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "fetch", "-q", "origin")
	if r.sandbox(clone, "rev-parse", "refs/remotes/origin/main") != main {
		t.Fatal("completed refresh did not serve current history")
	}
	r.expectHostUnchanged()
}

func TestFailedReviewRefreshPreservesCheckedSnapshot(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	installReviewHelper(t, r)
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeSSH(t, r.root, r.git, clone)
	client := func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := gitCommand(ctx, r.git, r.project, "jailbox", "fetch", "--prune", "jailbox")
		output, err := cmd.CombinedOutput()
		if ctx.Err() != nil {
			t.Fatal("review fetch timed out")
		}
		return string(output), err
	}
	r.sandbox(clone, "checkout", "-q", "-b", "work")
	r.write(clone, "tracked", "checked work")
	r.sandbox(clone, "commit", "-qam", "work")
	tip := r.sandbox(clone, "rev-parse", "HEAD")
	if output, err := client(); err != nil {
		t.Fatalf("initial review fetch: %v: %s", err, output)
	}
	served, err := r.state.CachePath(ServedCache, "")
	if err != nil {
		t.Fatal(err)
	}
	before := r.run(served, "for-each-ref", "--format=%(refname) %(objectname)")
	hostBefore := r.run(r.project, "for-each-ref", "--format=%(refname) %(objectname)")
	r.sandbox(clone, "switch", "-q", "--detach")
	r.sandbox(clone, "branch", "-D", "work")
	r.sandbox(clone, "switch", "-qc", "work/sub")
	r.write(clone, "tracked", "unreviewed work")
	r.sandbox(clone, "commit", "-qam", "new work")
	newTip := r.sandbox(clone, "rev-parse", "HEAD")
	ssh := filepath.Join(r.root, "fake-ssh-bin", "ssh")
	workingSSH, err := os.ReadFile(ssh)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ssh, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := client()
	r.expectRefused(output, err, "could not refresh the sandbox's branches; no new review state was published")
	assertUnchanged := func() {
		t.Helper()
		if r.run(served, "for-each-ref", "--format=%(refname) %(objectname)") != before ||
			r.run(r.project, "for-each-ref", "--format=%(refname) %(objectname)") != hostBefore {
			t.Fatal("failed review refresh changed checked or host refs")
		}
		if r.run(served, "rev-parse", "refs/heads/work") != tip {
			t.Fatal("failed review refresh lost old checked history")
		}
		if err := gitCommand(context.Background(), r.git, served, "", "cat-file", "-e", newTip).Run(); err == nil {
			t.Fatal("failed review refresh copied new work into served storage")
		}
	}
	assertUnchanged()
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	r.run(r.project, "update-ref", "-d", "refs/remotes/jailbox/work")
	for range 2 {
		output, err = client()
		expectUnfinishedFetch(t, output, err)
		assertUnchanged()
	}
	r.write(r.root, "ssh_config", "Host fixture\n")

	// Cancel an in-flight native incoming fetch at a known rendezvous. Call
	// the production helper with the same cancellation context as its CLI.
	// It must not acknowledge the Git connection or serve its old snapshot.
	if err := os.WriteFile(ssh, workingSSH, 0700); err != nil {
		t.Fatal(err)
	}
	incoming := testCachePath(t, r.state, IncomingCache, "")
	// Start this interruption from a completed copy, independently of
	// the connection failure above.
	if err := os.WriteFile(filepath.Join(incoming, branchSnapshotFile), []byte("complete\n"), 0600); err != nil {
		t.Fatal(err)
	}
	hooks := filepath.Join(incoming, "hooks")
	if err := os.MkdirAll(hooks, 0700); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(hooks, "gate")
	ready, release := gateScript(t, r, gate, "exit 0")
	t.Setenv("RELAY_TEST_GATE", gate)
	hook := filepath.Join(hooks, "reference-transaction")
	if err := os.WriteFile(hook, []byte(`#!/bin/sh
if [ "$1" = prepared ]; then
    while read -r old new ref; do
        if [ "$ref" = refs/heads/work/sub ]; then exec "$RELAY_TEST_GATE"; fi
    done
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	go func() {
		for {
			if _, err := os.Stat(ready); err == nil {
				cancel()
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	var transcript bytes.Buffer
	err = RunReviewHelper(ctx, []string{"jailbox", "jailbox::" + relayTestProjectID}, r.project, r.stateHome,
		strings.NewReader("capabilities\nconnect git-upload-pack\n"), &transcript, io.Discard)
	if !errors.Is(err, context.Canceled) || transcript.String() != "connect\n\n" {
		t.Fatalf("interrupted refresh did not refuse the connection: %v, %q", err, transcript.String())
	}
	assertUnchanged()
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	// Killing Git in the prepared transaction can strand its lock file.
	if err := os.Remove(filepath.Join(incoming, "refs/heads/work/sub.lock")); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if r.run(incoming, "for-each-ref", "--format=%(refname)", "refs/heads/work", "refs/heads/work/sub") != "" {
		t.Fatal("did not interrupt between pruning work and writing work/sub")
	}
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	output, err = client()
	expectUnfinishedFetch(t, output, err)
	if r.run(r.project, "for-each-ref", "--format=%(refname)", "refs/remotes/jailbox/work") != "" ||
		r.run(r.project, "rev-parse", "jailbox/main") != r.base || r.sandbox(clone, "rev-parse", "work/sub") != newTip {
		t.Fatal("prune should remove only the missing tracking branch")
	}
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := client(); err != nil {
		t.Fatalf("recovered review fetch: %v: %s", err, output)
	}
	if r.run(r.project, "rev-parse", "refs/remotes/jailbox/work/sub") != newTip ||
		r.run(r.project, "rev-parse", "HEAD") != r.base {
		t.Fatal("successful retry did not publish and prune the expected checked branches")
	}
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	if output, err := client(); err != nil || strings.Contains(output, "did not finish") {
		t.Fatalf("stopped fetch after recovery: %v: %s", err, output)
	}
}

func expectUnfinishedFetch(t *testing.T, output string, err error) {
	t.Helper()
	if err != nil || !strings.Contains(output, "update did not finish") || !strings.Contains(output, "old or missing") {
		t.Fatalf("expected stopped fetch with unfinished update warning: %v: %s", err, output)
	}
}

func TestStoppedFetchRequiresFirstSuccessfulRefresh(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	incoming := testCachePath(t, r.state, IncomingCache, "")
	fetch := func() (string, error) {
		out, err := gitCommand(t.Context(), r.git, r.project, "jailbox", "fetch", "jailbox").CombinedOutput()
		return string(out), err
	}
	for _, phase := range []string{"initial", "replacement"} {
		if phase == "replacement" {
			if err := os.Remove(filepath.Join(incoming, "HEAD")); err != nil {
				t.Fatal(err)
			}
		}
		r.write(filepath.Join(r.root, "fake-ssh-bin"), "ssh", "#!/bin/sh\nexit 1\n")
		out, err := fetch()
		r.expectRefused(out, err, "could not refresh")
		if err := os.Remove(r.sshConfig); err != nil {
			t.Fatal(err)
		}
		out, err = fetch()
		r.expectRefused(out, err, "no sandbox branch snapshot")
		r.write(r.root, "ssh_config", "Host fixture\n")
		fakeSSH(t, r.root, r.git, r.state.ClonePath())
		if out, err := fetch(); err != nil {
			t.Fatal(phase, err, out)
		}
	}
}

func TestMirrorInspectionPreservesView(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	ctx := t.Context()
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "origin")
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	before, err := os.ReadFile(filepath.Join(mirror, mirrorViewFile))
	if err != nil {
		t.Fatal(err)
	}
	check := func(err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), mirror) {
			t.Fatalf("missing cache diagnostic: %v", err)
		}
		r.expectFile(mirror, mirrorViewFile, string(before))
		if got := r.run(mirror, "rev-parse", "refs/heads/main"); got != r.base {
			t.Fatal("mirror tip changed")
		}
	}
	m, err := r.state.readActiveManifest()
	if err != nil {
		t.Fatal(err)
	}
	restore := breakCacheConfig(t, mirror)
	err = r.state.refreshReviewMirror(ctx, m, "origin", io.Discard)
	out, fetchErr := r.try(clone, "fetch", "origin")
	if fetchErr == nil || strings.Contains(out, r.root) || strings.Contains(out, "private-invalid") {
		t.Fatalf("sandbox cache failure: %v %s", fetchErr, out)
	}
	restore()
	check(err)
	m.Git = failingGit(t, r)
	t.Setenv("TEST_FAIL_COMMAND", "get-url")
	var warning strings.Builder
	if err := r.state.prepareMirrors(ctx, m, []hostRemote{{name: "fork"}, {name: "origin"}}, &warning); err != nil || !strings.Contains(warning.String(), "address of host remote origin") {
		t.Fatal(err, warning.String())
	}
	expectMissing(t, filepath.Join(mirror, mirrorViewFile))
	if err := r.state.refreshReviewMirror(ctx, m, "origin", io.Discard); err == nil || !strings.Contains(err.Error(), "address of host remote origin") {
		t.Fatal(err)
	}
	t.Setenv("TEST_FAIL_COMMAND", "")
	r.sandbox(clone, "fetch", "origin")
	if err := os.Rename(r.upstream, r.upstream+".offline"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_FAIL_COMMAND", "fsck")
	check(r.state.refreshReviewMirror(ctx, m, "origin", io.Discard))
	if err := os.Rename(r.upstream+".offline", r.upstream); err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "fetch", "origin")
}

func TestPackedHistoryAccess(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory search and file read permissions")
	}
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "origin")
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	r.run(mirror, "repack", "-ad")
	tip := r.advance(r.upstream, "main", "loose tip")
	r.run(mirror, "-c", "fetch.unpackLimit=1000", "fetch", r.upstream, "main:refs/heads/main")
	r.sandbox(clone, "fetch", "origin")
	m, err := r.state.readActiveManifest()
	if err != nil {
		t.Fatal(err)
	}
	view, err := os.ReadFile(filepath.Join(mirror, mirrorViewFile))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(r.upstream, r.upstream+".offline"); err != nil {
		t.Fatal(err)
	}
	packs := filepath.Join(mirror, "objects", "pack")
	indexes, err := filepath.Glob(filepath.Join(packs, "*.idx"))
	if err != nil || len(indexes) != 1 {
		t.Fatal(indexes, err)
	}
	for _, tc := range []struct {
		name, path    string
		mode, restore os.FileMode
	}{
		{"directory", packs, 0400, 0700},
		{"index", indexes[0], 0, 0400},
		{"pack", strings.TrimSuffix(indexes[0], ".idx") + ".pack", 0, 0400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.Chmod(tc.path, tc.mode); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := os.Chmod(tc.path, tc.restore); err != nil {
					t.Error(err)
				}
			}()
			if got := r.run(mirror, "cat-file", "-t", tip); got != "commit" {
				t.Fatal(got)
			}
			if err := r.state.refreshReviewMirror(t.Context(), m, "origin", io.Discard); err == nil || !strings.Contains(err.Error(), mirror) {
				t.Errorf("expected cache inspection error: %v", err)
			}
		})
		r.expectFile(mirror, mirrorViewFile, string(view))
		if broken, err := brokenHistory(t.Context(), r.git, mirror); broken || err != nil {
			t.Fatalf("restored pack: %t %v", broken, err)
		}
	}
}

func TestBranchNameConflicts(t *testing.T) {
	r := startReviewFixture(t, ModeHold, true)
	clone := r.state.ClonePath()
	hostFetch := func(args ...string) (string, error) {
		cmd := gitCommand(t.Context(), r.git, r.project, "jailbox", append(append([]string{"fetch"}, args...), "jailbox")...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	previous := ""
	for _, name := range []string{"a", "a/b", "a"} {
		if previous != "" {
			r.run(r.upstream, "branch", "-D", previous)
			r.sandbox(clone, "branch", "-D", previous)
		}
		r.run(r.upstream, "branch", name, "main")
		r.sandbox(clone, "branch", name, "HEAD")
		if previous != "" {
			// The relay should already have the new name even when the client's
			// ordinary tracking ref prevents Git from recording it.
			if out, err := r.try(clone, "fetch", "origin"); err != nil && !strings.Contains(out, "origin/"+name) {
				t.Fatal(err, out)
			}
			if out, err := hostFetch(); err != nil && !strings.Contains(out, "jailbox/"+name) {
				t.Fatal(err, out)
			}
		}
		for _, cache := range []string{testCachePath(t, r.state, MirrorCache, "origin"), testCachePath(t, r.state, IncomingCache, ""), testCachePath(t, r.state, ServedCache, "")} {
			if previous != "" && r.run(cache, "rev-parse", "refs/heads/"+name) != r.base {
				t.Fatal("missing renamed branch", cache)
			}
		}
		r.sandbox(clone, "fetch", "--prune", "origin")
		if out, err := hostFetch("--prune"); err != nil {
			t.Fatal(err, out)
		}
		for dir, remote := range map[string]string{clone: "origin", r.project: "jailbox"} {
			if r.run(dir, "rev-parse", "refs/remotes/"+remote+"/"+name) != r.base {
				t.Fatal("missing tracking branch", name)
			}
		}
		previous = name
	}
}

func TestIncompleteReviewSnapshot(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	incoming := testCachePath(t, r.state, IncomingCache, "")
	served := testCachePath(t, r.state, ServedCache, "")
	fetch := func() error {
		_, err := gitCommand(t.Context(), r.git, r.project, "jailbox", "fetch", "--prune", "jailbox").CombinedOutput()
		return err
	}
	if err := fetch(); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(incoming, branchSnapshotFile)
	if err := os.Truncate(marker, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	if err := fetch(); err == nil {
		t.Fatal("stopped fetch accepted an empty marker")
	}
	r.write(r.root, "ssh_config", "Host fixture\n")
	if err := fetch(); err != nil {
		t.Fatal("live fetch did not repair an empty marker", err)
	}
	r.expectFile(incoming, branchSnapshotFile, "complete\n")
	r.sandbox(clone, "branch", "-m", "replacement")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(marker, 0700); err != nil {
		t.Fatal(err)
	}
	r.write(marker, "keep", "")
	if err := fetch(); err == nil || r.run(incoming, "rev-parse", "sandbox-work") != r.base {
		t.Fatal("refresh proceeded with a marker that could not be removed")
	}
	if err := os.RemoveAll(marker); err != nil {
		t.Fatal(err)
	}
	// An inspection failure after pruning does not authorize replacement.
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	m.Git = failingGit(t, r)
	t.Setenv("TEST_FAIL_COMMAND", "fsck")
	if err := os.WriteFile(marker, []byte("invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r.write(incoming, "refs/heads/replacement.lock", "keep")
	err = r.state.refreshReviewIncoming(t.Context(), m, incoming)
	if err == nil || !strings.Contains(err.Error(), incoming) || r.run(incoming, "for-each-ref", "--format=%(refname)", "refs/heads/sandbox-work") != "" {
		t.Fatal("expected failed inspection after pruning", err)
	}
	r.expectFile(incoming, "refs/heads/replacement.lock", "keep")
	expectMissing(t, marker)
	if err := os.Remove(filepath.Join(incoming, "refs/heads/replacement.lock")); err != nil {
		t.Fatal(err)
	}
	// Block publication between transactions. No reader may accept the
	// missing branch as a completed deletion, even on a stopped fetch.
	r.write(served, "refs/heads/replacement.lock", "")
	if err := fetch(); err == nil || r.run(served, "for-each-ref", "--format=%(refname)", "refs/heads/sandbox-work") != "" {
		t.Fatal("expected partial publication")
	}
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	if err := fetch(); err == nil || r.run(r.project, "rev-parse", "jailbox/sandbox-work") != r.base {
		t.Fatal("served a partial snapshot")
	}
	if err := os.Remove(filepath.Join(served, "refs/heads/replacement.lock")); err != nil {
		t.Fatal(err)
	}
	if err := fetch(); err != nil || r.run(r.project, "rev-parse", "jailbox/replacement") != r.base {
		t.Fatal("failed to repair publication", err)
	}
}

func failingGit(t *testing.T, r relayFixture) []byte {
	t.Helper()
	wrapper := filepath.Join(r.root, "fail-inspection")
	t.Setenv("TEST_NATIVE_GIT", r.git)
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
for arg do
    if [ "$arg" = "$TEST_FAIL_COMMAND" ]; then exit 2; fi
done
exec "$TEST_NATIVE_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	return []byte(wrapper)
}

func TestMirrorAddressTransitions(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	tip := r.advance(r.upstream, "main", "only at original remote")
	sensitive := r.upstream + "%private"
	other := r.fork + "%private"
	for target, link := range map[string]string{r.upstream: sensitive, r.fork: other} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	restart := func(address string, keep bool) {
		t.Helper()
		r.run(r.project, "remote", "set-url", "origin", address)
		r.relaunch(ModeHold, false, PushAllow{})
		expectMissing(t, filepath.Join(mirror, mirrorViewFile))
		if _, err := localGit(t.Context(), r.git, mirror, "", "cat-file", "-e", tip); (err == nil) != keep {
			t.Fatalf("address %s: expected old object retained=%t: %v", address, keep, err)
		}
		if !keep && r.run(mirror, "for-each-ref") != "" {
			t.Fatal("address change retained refs")
		}
	}
	fetch := func() { r.sandbox(clone, "fetch", "--prune", "origin") }
	fetch()
	restart(sensitive, false)
	fetch()
	view, err := os.ReadFile(filepath.Join(mirror, mirrorViewFile))
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := addressFingerprint(sensitive, sensitive)
	if bytes.Contains(view, []byte(digest)) || bytes.Contains(view, []byte(sensitive)) {
		t.Fatal("durable sensitive address")
	}
	restart(sensitive, true)
	fetch()
	for _, unreadable := range []bool{false, true} {
		if unreadable {
			// Repeat the transition with an intervening unreadable address.
			r.run(r.project, "remote", "set-url", "origin", sensitive)
			r.relaunch(ModeHold, false, PushAllow{})
			fetch()
			broken := r
			broken.git = string(failingGit(t, r))
			t.Setenv("TEST_FAIL_COMMAND", "get-url")
			broken.relaunch(ModeHold, false, PushAllow{})
			expectMissing(t, filepath.Join(mirror, mirrorViewFile))
			t.Setenv("TEST_FAIL_COMMAND", "")
		}
		restart(other, true)
		// Fail the first fetch before it can replace the seed. A mistaken
		// reset at fetch time would now be visible.
		if err := os.Rename(other, other+".offline"); err != nil {
			t.Fatal(err)
		}
		out, err := r.try(clone, "fetch", "origin")
		r.expectRefused(out, err, "could not fetch")
		expectMissing(t, filepath.Join(mirror, mirrorViewFile))
		if r.run(mirror, "rev-parse", "main") != tip {
			t.Fatal("lost previous download")
		}
		if err := os.Rename(other+".offline", other); err != nil {
			t.Fatal(err)
		}
		// Neither checks nor fetches can use the previous server's private tip.
		got := r.sandbox(clone, "fetch", "--negotiate-only", "--negotiation-tip="+tip, "jailbox-check")
		if strings.Contains(got, tip) {
			t.Fatal("acknowledged previous server's tip")
		}
		fetch()
		if _, err := localGit(t.Context(), r.git, mirror, "", "cat-file", "-e", tip); err == nil {
			t.Fatal("old tip survived isolation")
		}
		if r.run(mirror, "rev-parse", "main") != r.base {
			t.Fatal("served wrong remote")
		}
	}
	restart(r.upstream, false)
	fetch()
	restart(r.fork, false)
	fetch()
	// An older view cannot distinguish a random ID from a digest, even
	// when the digest happens to match the current safe address.
	old, err := readMirrorView(mirror)
	if err != nil || old == nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mirror, mirrorViewFile), []byte(`{"Address":"`+old.Address+`","Tips":["`+r.base+`"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	restart(r.fork, false)
}

func TestSessionAddressChangeBeforeRetry(t *testing.T) {
	for _, completed := range []bool{false, true} {
		t.Run(fmt.Sprintf("completed=%t", completed), func(t *testing.T) {
			r := newRelayFixture(t, ModeHold, false)
			mirror := testCachePath(t, r.state, MirrorCache, "origin")
			clone := r.state.ClonePath()
			original := r.upstream + "%private"
			if err := os.Symlink(r.upstream, original); err != nil {
				t.Fatal(err)
			}
			r.run(r.project, "remote", "set-url", "origin", original)
			r.relaunch(ModeHold, false, PushAllow{})
			tip := r.advance(r.upstream, "main", "previous server")
			if completed {
				r.sandbox(clone, "fetch", "origin")
			} else {
				r.run(r.upstream, "branch", "blocked", "main")
				r.write(mirror, "refs/heads/blocked.lock", "")
				out, err := r.try(clone, "fetch", "origin")
				r.expectRefused(out, err, "could not fetch")
				expectMissing(t, filepath.Join(mirror, mirrorViewFile))
			}
			if r.run(mirror, "rev-parse", "main") != tip {
				t.Fatal("first fetch did not write data")
			}
			// Force the retry offline so a later clean copy cannot mask reuse.
			r.run(r.root, "config", "--file", os.Getenv("RELAY_TEST_GLOBAL"), "url."+r.fork+"%offline.insteadOf", original)
			out, err := r.try(clone, "fetch", "origin")
			r.expectRefused(out, err, "could not fetch")
			expectMissing(t, filepath.Join(mirror, mirrorViewFile))
			if _, err := localGit(t.Context(), r.git, mirror, "", "cat-file", "-e", tip); err == nil || r.run(mirror, "for-each-ref") != "" {
				t.Fatal("new address reused old data")
			}
		})
	}
}

func TestEmptyRemoteAddressIsLocalFailure(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	for _, key := range []string{"pushurl", "url"} {
		r.run(r.project, "config", "remote.fork."+key, "")
		r.relaunch(ModeHold, false, PushAllow{})
		r.sandbox(r.state.ClonePath(), "fetch", "origin")
		if out, err := r.try(r.state.ClonePath(), "fetch", "fork"); err != nil && strings.Contains(out, "cache unavailable") {
			t.Fatal(out)
		}
	}
}

func TestFullDiskAdviceDuringTransfer(t *testing.T) {
	for _, tc := range []struct {
		name, remote, command string
		projectConfig         bool
		full                  func(relayFixture) string
		advice                bool
	}{
		{"push", "origin", "receive-pack", false, func(r relayFixture) string { return testCachePath(t, r.state, MirrorCache, "origin") }, true},
		{"check", forwardproto.CheckRemote, "receive-pack", false, func(r relayFixture) string { return testCachePath(t, r.state, IncomingCache, "") }, true},
		// Project settings run Git in the host checkout, but it writes to the mirror.
		{"project settings, full relay", "origin", "fetch", true, func(r relayFixture) string { return testCachePath(t, r.state, MirrorCache, "origin") }, true},
		{"project settings, full checkout", "origin", "fetch", true, func(r relayFixture) string { return r.project }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRelayFixture(t, ModeDirect, tc.projectConfig)
			t.Setenv("RELAY_TEST_NATIVE_GIT", r.git)
			wrapper := filepath.Join(r.root, "fixture-git")
			script := `#!/bin/sh
for arg do
    if [ "$arg" = "$RELAY_TEST_FAIL" ]; then
        echo "error: couldn't close 'HEAD.lock'" >&2
        exit 1
    fi
done
exec "$RELAY_TEST_NATIVE_GIT" "$@"
`
			if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			r.git = wrapper
			r.relaunch(ModeDirect, tc.projectConfig, PushAllow{})
			t.Setenv("RELAY_TEST_FAIL", tc.command)
			full, available := tc.full(r), availableSpace
			t.Cleanup(func() { availableSpace = available })
			availableSpace = func(path string) (uint64, error) {
				if path == full {
					return 0, nil
				}
				return lowSpace, nil
			}
			var output, diagnostics strings.Builder
			err := Transfer(t.Context(), r.state.root, tc.remote, "git-receive-pack", strings.NewReader(""), &output, &diagnostics)
			message := output.String() + diagnostics.String()
			if err == nil || strings.Contains(message, spaceAdvice) != tc.advice || strings.Contains(message, "may be the cause") != tc.advice {
				t.Errorf("unexpected result: %v, %q", err, message)
			}
			if strings.Contains(message, "HEAD.lock") {
				t.Errorf("private Git output reached the client: %q", message)
			}
		})
	}
}

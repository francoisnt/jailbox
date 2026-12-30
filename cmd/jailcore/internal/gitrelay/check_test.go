package gitrelay

import (
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"golang.org/x/sys/unix"
)

func TestCheckRemotePolicyModes(t *testing.T) {
	for _, mode := range []Mode{ModeHold, ModeDirect} {
		t.Run(string(mode), func(t *testing.T) {
			r := newRelayFixture(t, mode, false)
			clone := r.state.ClonePath()
			incoming := testCachePath(t, r.state, IncomingCache, "")
			r.sandbox(clone, "fetch", "--all")
			r.sandbox(clone, "fetch", "jailbox-check")
			if refs := r.sandbox(clone, "ls-remote", "jailbox-check"); refs != "" {
				t.Fatalf("check remote advertised refs: %s", refs)
			}
			// A real review fetch can populate incoming. Those refs must
			// still be absent from the check endpoint's advertisement.
			r.run(incoming, "fetch", "--no-tags", r.project, "refs/heads/main:refs/heads/main")
			before := r.run(incoming, "for-each-ref")
			r.write(clone, "tracked", "allowed change")
			r.sandbox(clone, "commit", "-qam", "allowed change")
			output := r.sandbox(clone, "push", "jailbox-check", "HEAD")
			if !strings.Contains(output, "pushed commits only") || !strings.Contains(output, "Nothing was published") {
				t.Fatalf("check did not explain the scope of its pass: %s", output)
			}
			allowed := r.sandbox(clone, "rev-parse", "HEAD")
			ack := r.sandbox(clone, "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check")
			if !slices.Contains(strings.Fields(ack), allowed) {
				t.Fatalf("check acknowledged %q, expected its previous upload %s", ack, allowed)
			}
			if got := r.run(incoming, "for-each-ref"); got != before {
				t.Fatalf("check changed incoming refs: %q", got)
			}
			if got := r.sandbox(clone, "for-each-ref", "refs/remotes/jailbox-check/"); got != "" {
				t.Fatalf("check created a sandbox tracking ref: %s", got)
			}
			r.write(clone, "protected", "refused change")
			r.sandbox(clone, "commit", "-qam", "refused change")
			refused := r.sandbox(clone, "rev-parse", "HEAD")
			if mode == ModeDirect {
				output, err := r.try(clone, "push", "origin", "HEAD:refs/heads/blocked")
				r.expectRefused(output, err, "read-only path \"protected\"")
				// A refused real push leaves the object in the mirror,
				// outside the completed view. The check asks for it again.
				ack := r.sandbox(clone, "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check")
				if slices.Contains(strings.Fields(ack), refused) {
					t.Fatalf("check acknowledged an object outside the mirror view: %q", ack)
				}
			}
			output, err := r.try(clone, "-c", "push.negotiate=true", "push", "--porcelain", "--quiet", "jailbox-check", "HEAD:refs/heads/other")
			r.expectRefused(output, err, "read-only path \"protected\"")
			if !strings.Contains(output, "[remote rejected] ("+forwardproto.CheckRefusal) {
				t.Fatalf("Git did not report a typed policy refusal: %s", output)
			}
			if !strings.Contains(output, pathpolicy.RulesFile) {
				t.Fatal("check refusal omits the launch rules")
			}
			ack = r.sandbox(clone, "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check")
			if !slices.Contains(strings.Fields(ack), refused) {
				t.Fatalf("refused upload became invisible to negotiation: %q", ack)
			}
			empty := filepath.Join(r.root, "empty")
			r.run(r.root, "init", "--quiet", empty)
			checkURL := r.sandbox(clone, "remote", "get-url", "jailbox-check")
			output, err = r.try(empty, "fetch", checkURL, refused)
			if err == nil {
				t.Fatalf("check served an unchecked object: %s", output)
			}
			if _, err := localGit(context.Background(), r.git, filepath.Join(empty, ".git"), "", "cat-file", "-e", refused); err == nil {
				t.Fatal("unchecked object reached the download repository")
			}
			if tip := r.upstreamRef(r.upstream, "refs/heads/main"); tip != r.base {
				t.Fatalf("check changed the upstream: %s", tip)
			}
			r.expectHostUnchanged()
			fakeSSH(t, r.root, r.git, clone)
			installReviewHelper(t, r)
			if err := os.WriteFile(r.sshConfig, []byte("# fake SSH config\n"), 0600); err != nil {
				t.Fatal(err)
			}
			fetch := gitCommand(context.Background(), r.git, r.project, "jailbox", "fetch", "jailbox")
			report, err := fetch.CombinedOutput()
			if err != nil || !strings.Contains(string(report), "not serving branch") {
				t.Fatalf("host review did not exclude the refused check branch: %v: %s", err, report)
			}
			served := testCachePath(t, r.state, ServedCache, "")
			if _, err := localGit(context.Background(), r.git, served, "", "cat-file", "-e", refused); err == nil {
				t.Fatal("an unchecked upload reached the served repository")
			}
		})
	}
}

func TestConcurrentChecksUseTheirOwnCompletedMirrorView(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	scratch := filepath.Join(r.root, "view-change")
	r.run(r.root, "clone", "--quiet", r.upstream, scratch)
	r.write(scratch, "protected", "first upstream view")
	r.run(scratch, "add", "protected")
	r.commit(scratch)
	r.run(scratch, "push", "origin", "HEAD")
	r.sandbox(clone, "fetch", "origin")
	r.sandbox(clone, "switch", "-c", "candidate", "origin/main")
	r.write(clone, "tracked", "sandbox change")
	r.sandbox(clone, "commit", "-qam", "candidate")
	tip := r.sandbox(clone, "rev-parse", "HEAD")
	fakeSSH(t, r.root, r.git, clone)
	installReviewHelper(t, r)
	if err := os.WriteFile(r.sshConfig, []byte("# fake SSH config\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	ready, release := gateScript(t, r, filepath.Join(r.state.hooksPath(), "pre-receive"), "exit 0")
	defer release()
	first := startFixtureOperation(t, r, gitCommand(ctx, r.git, clone, "ext", "push", "jailbox-check", "HEAD"))
	first.waitFor(t, ctx, "check upload in Git quarantine", func() bool {
		_, err := os.Stat(ready)
		return err == nil
	})

	review := startFixtureOperation(t, r, gitCommand(ctx, r.git, r.project, "jailbox", "fetch", "jailbox"))
	second := startFixtureOperation(t, r, gitCommand(ctx, r.git, clone, "ext",
		"-c", "push.negotiate=true", "push", "jailbox-check", "HEAD"))
	review.waitFor(t, ctx, "review to wait for the check upload", func() bool {
		return strings.Contains(review.output(t), "waiting for an active Git review fetch")
	})
	r.run(r.upstream, "update-ref", "refs/heads/main", r.base)
	if output, err := r.tryContext(ctx, clone, "fetch", "origin"); err != nil {
		t.Fatalf("mirror refresh waited for the check upload: %v: %s", err, output)
	}
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	view, err := readMirrorView(mirror)
	if err != nil || view == nil || !slices.Equal(view.Tips, []string{r.base}) {
		t.Fatalf("refresh did not publish its new view: %+v, %v", view, err)
	}
	// Use an observer for the GC command so the assertion does not depend
	// on Git's auto-GC thresholds. The check pins the old view's objects.
	marker := filepath.Join(r.root, "maintenance-ran")
	t.Setenv("RELAY_TEST_MAINTENANCE", marker)
	gc := filepath.Join(r.root, "observe-maintenance")
	if err := os.WriteFile(gc, []byte("#!/bin/sh\n: > \"$RELAY_TEST_MAINTENANCE\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	maintainPinnedCache(ctx, gc, mirror, io.Discard)
	expectMissing(t, marker)
	incoming := testCachePath(t, r.state, IncomingCache, "")
	if _, err := localGit(ctx, r.git, incoming, "", "cat-file", "-e", tip); err == nil {
		t.Fatal("pending check objects were visible before leaving quarantine")
	}

	release()
	first.wait(t, ctx)
	review.wait(t, ctx)
	select {
	case <-second.done:
		r.expectRefused(second.output(t), second.err, "read-only path \"protected\"")
	case <-ctx.Done():
		t.Fatal("second check did not finish")
	}
	if !strings.Contains(review.output(t), `not serving branch "candidate"`) {
		t.Fatalf("review used stale trust after refresh: %s", review.output(t))
	}
	maintainPinnedCache(ctx, gc, mirror, io.Discard)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("maintenance remained blocked after the check: %v", err)
	}
	if _, err := localGit(ctx, r.git, incoming, "", "cat-file", "-e", tip); err != nil {
		t.Fatalf("the concurrent operations damaged the uploaded commit: %v", err)
	}
}

func TestCheckAndReviewUseCompletedMirrorWithoutWaitingForTransfer(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	scratch := filepath.Join(r.root, "upstream-change")
	r.run(r.root, "clone", "--quiet", r.upstream, scratch)
	r.write(scratch, "protected", "verified upstream change")
	r.run(scratch, "add", "protected")
	r.commit(scratch)
	r.run(scratch, "push", "origin", "HEAD")
	r.sandbox(clone, "fetch", "origin")
	r.sandbox(clone, "switch", "-c", "integrated")
	r.write(clone, "tracked", "sandbox work")
	r.sandbox(clone, "commit", "-qam", "sandbox work")
	r.sandbox(clone, "merge", "--no-edit", "origin/main")
	tip := r.sandbox(clone, "rev-parse", "HEAD")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	mirrorLock, err := r.state.CacheLock(ctx, MirrorCache, "origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer mirrorLock.Close()
	if output, err := r.tryContext(ctx, clone, "push", "jailbox-check", "HEAD"); err != nil {
		t.Fatalf("check failed while the upstream transfer lock was held: %v: %s", err, output)
	}

	fakeSSH(t, r.root, r.git, clone)
	installReviewHelper(t, r)
	if err := os.WriteFile(r.sshConfig, []byte("# fake SSH config\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fetch := gitCommand(ctx, r.git, r.project, "jailbox", "fetch", "jailbox")
	if output, err := fetch.CombinedOutput(); err != nil {
		t.Fatalf("host review failed while the upstream transfer lock was held: %v: %s", err, output)
	}
	if got := r.upstreamRef(r.project, "refs/remotes/jailbox/integrated"); got != tip {
		t.Fatalf("host review did not serve the checked merge: %s", got)
	}
}

func TestCheckIncrementalTransfers(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	writeRandom := func(directory, file string, size int) {
		data := make([]byte, size)
		rand.Read(data)
		if err := os.WriteFile(filepath.Join(directory, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeRandom(r.project, "common.bin", 16<<20)
	r.run(r.project, "add", "common.bin")
	r.commit(r.project)
	r.run(r.project, "push", "origin", "main")
	r.sandbox(clone, "fetch", "origin")
	common := r.sandbox(clone, "rev-parse", "origin/main")
	// Move the mirror beyond the clone without updating the clone's refs.
	r.advance(r.upstream, "main", "upstream tip ahead of the sandbox")
	r.sandbox(clone, "ls-remote", "origin")
	stats := filepath.Join(r.root, "check-bytes")
	t.Setenv("RELAY_TEST_CHECK_BYTES", stats)
	for _, scenario := range []string{"plain check", "negotiated check", "temporary commit"} {
		branch := strings.ReplaceAll(scenario, " ", "-")
		r.sandbox(clone, "switch", "-c", branch, "origin/main")
		for i, step := range []string{"small change", "2 MiB addition", "small follow-up", "next small follow-up"} {
			if scenario == "plain check" {
				r.sandbox(clone, "switch", branch)
			}
			if i == 1 {
				writeRandom(clone, "addition.bin", 2<<20)
			} else {
				r.write(clone, "tracked", step)
			}
			r.sandbox(clone, "add", "-A")
			args := []string{"push", "--quiet", "jailbox-check"}
			if scenario == "negotiated check" {
				args = append([]string{"-c", "push.negotiate=true"}, args...)
			}
			var negotiationTips []string
			if scenario == "temporary commit" {
				tree := r.sandbox(clone, "write-tree")
				temp := r.sandbox(clone, "commit-tree", tree, "-p", "HEAD", "-m", "temporary")
				args = append(args, temp+":refs/heads/check")
				negotiationTips = []string{"--negotiation-tip=" + temp}
			} else {
				r.sandbox(clone, "commit", "-qm", step)
				if scenario == "plain check" {
					r.sandbox(clone, "switch", "main")
					args = append(args, branch)
					negotiationTips = []string{"--negotiation-tip=refs/heads/*", "--negotiation-tip=refs/remotes/*", "--negotiation-tip=HEAD"}
				} else {
					args = append(args, "HEAD")
				}
			}
			if err := os.WriteFile(stats, nil, 0600); err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			if len(negotiationTips) != 0 {
				// Reproduce the container's preflight at the direct fixture
				// transport, which bypasses the forwarding client.
				fetch := append([]string{"fetch", "--no-write-fetch-head", "--negotiate-only"}, negotiationTips...)
				haves := r.sandbox(clone, append(fetch, "jailbox-check")...)
				if i == 0 && !slices.Contains(strings.Fields(haves), common) {
					t.Fatalf("preflight missed the common mirror ancestor: %q", haves)
				}
				t.Setenv("RELAY_TEST_CHECK_HAVES", strings.Join(strings.Fields(haves), " "))
			} else {
				t.Setenv("RELAY_TEST_CHECK_HAVES", "")
			}
			r.sandbox(clone, args...)
			elapsed := time.Since(start)
			raw, err := os.ReadFile(stats)
			if err != nil {
				t.Fatal(err)
			}
			var inbound, receive int
			for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
				var service string
				var size, micros int
				if _, err := fmt.Sscan(line, &service, &size, &micros); err != nil {
					t.Fatal(err)
				}
				inbound += size
				if service == "git-receive-pack" {
					receive = size
				}
			}
			t.Logf("%s, %s: %d B inbound (%d B receive-pack including framing), %s end-to-end", scenario, step, inbound, receive, elapsed.Round(time.Millisecond))
			if receive == 0 || receive > 3<<20 {
				t.Fatalf("check resent the common history: %d bytes", receive)
			}
			if i == 3 && receive > 8<<10 {
				t.Fatalf("check resent previous large uploads: %d bytes", receive)
			}
			if scenario == "temporary commit" {
				r.sandbox(clone, "commit", "-qm", step)
			}
		}
	}
}

func TestCheckDoesNotAcknowledgeHostTips(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(r.project, "protected", "host-only")
	r.run(r.project, "add", "protected")
	r.commit(r.project)
	private := r.run(r.project, "rev-parse", "HEAD")
	r.run(r.project, "update-ref", "refs/remotes/origin/host-only", private)
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	if err := os.RemoveAll(mirror); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeHold, false, PushAllow{})
	ctx := context.Background()
	if _, err := localGit(ctx, r.git, mirror, "", "cat-file", "-e", private); err != nil {
		t.Fatal("fixture did not put the host-only object in the mirror seed")
	}
	r.sandbox(clone, "fetch", "origin")
	if _, err := localGit(ctx, r.git, mirror, "", "cat-file", "-e", private); err == nil {
		t.Fatal("the mirror available to check receive-pack still contains the host-only seed object")
	}
	r.run(clone, "fetch", r.project, private)
	r.sandbox(clone, "switch", "--detach", private)
	// A check can trust a host-only change even though it cannot negotiate
	// against it. Negotiation confirms it only after the sandbox uploads it.
	before := r.sandbox(clone, "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check")
	if strings.Contains(before, private) {
		t.Fatal("check acknowledged a host-only commit")
	}
	r.sandbox(clone, "push", "jailbox-check", "HEAD:refs/heads/host-based")
	if got := r.sandbox(clone, "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check"); !slices.Contains(strings.Fields(got), private) {
		t.Fatalf("check did not acknowledge the sandbox-uploaded commit: %q", got)
	}
}

func TestCheckMirrorTrustEndsWhenEffectiveAddressChanges(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	ctx := context.Background()
	scratch := filepath.Join(r.root, "address-change")
	r.run(r.root, "clone", "--quiet", r.upstream, scratch)
	r.write(scratch, "protected", "upstream change")
	r.run(scratch, "add", "protected")
	r.commit(scratch)
	r.run(scratch, "push", "origin", "HEAD")
	tip := r.run(scratch, "rev-parse", "HEAD")
	r.sandbox(clone, "fetch", "origin")
	r.sandbox(clone, "switch", "-c", "integration", "origin/main")
	r.sandbox(clone, "push", "jailbox-check", "HEAD")
	before, err := readMirrorView(testCachePath(t, r.state, MirrorCache, "origin"))
	if err != nil || before == nil || len(before.Tips) != 1 || before.Tips[0] != tip {
		t.Fatalf("mirror view did not publish the fetched tip: %+v, %v", before, err)
	}
	if _, err := localGit(ctx, r.git, r.project, "", "cat-file", "-e", tip); err == nil {
		t.Fatal("test tip was already known to the host")
	}
	global := r.root + "/rewrite"
	r.run(r.root, "config", "--file", global, "url."+r.fork+".insteadOf", r.upstream)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	r.relaunch(ModeHold, false, PushAllow{})
	if view, err := readMirrorView(testCachePath(t, r.state, MirrorCache, "origin")); err != nil || view != nil {
		t.Fatalf("relaunch retained a view from the previous address: %+v, %v", view, err)
	}
	output, err := r.try(clone, "push", "jailbox-check", "HEAD")
	r.expectRefused(output, err, "read-only path \"protected\"")
	r.run(r.project, "fetch", r.upstream, "main:refs/heads/host-accepted-policy")
	r.sandbox(clone, "push", "jailbox-check", "HEAD")
}

func TestSensitiveMirrorTrustEndsWithSession(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	r.run(r.project, "remote", "set-url", "--push", "origin", "https://example.invalid/repo?token=PRIVATE")
	r.relaunch(ModeDirect, false, PushAllow{})
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	fetch := func() string {
		t.Helper()
		r.sandbox(r.state.ClonePath(), "fetch", "origin")
		view, err := readMirrorView(mirror)
		if err != nil || view == nil {
			t.Fatalf("missing completed mirror view: %v", err)
		}
		return view.Address
	}
	first := fetch()
	if fetch() != first {
		t.Fatal("unchanged destination lost its binding during the session")
	}
	r.relaunch(ModeDirect, false, PushAllow{})
	if view, err := readMirrorView(mirror); err != nil || view != nil {
		t.Fatalf("fresh launch retained a sensitive mirror view: %+v, %v", view, err)
	}
	if fetch() == first {
		t.Fatal("sensitive mirror identifier survived across sessions")
	}
}

func TestCheckWaitingForReviewReturnsBusy(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	lock, err := r.state.CacheLock(t.Context(), ServedCache, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	synctest.Test(t, func(t *testing.T) {
		var output strings.Builder
		start := time.Now()
		err := Transfer(t.Context(), r.state.root, forwardproto.CheckRemote, "git-receive-pack", strings.NewReader(""), &output, io.Discard)
		if err == nil || !strings.Contains(output.String(), "the Git relay is busy") || time.Since(start) != 10*time.Second {
			t.Fatalf("check after %v: %v: %s", time.Since(start), err, output.String())
		}
	})
}

func TestCheckRejectsOversizedUpload(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "origin")
	file, err := os.OpenFile(filepath.Join(clone, "large.bin"), os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := file.Truncate(checkPackLimit + 1<<20)
	if closeErr := file.Close(); writeErr != nil || closeErr != nil {
		t.Fatalf("prepare oversized upload: %v, %v", writeErr, closeErr)
	}
	r.sandbox(clone, "-c", "core.compression=0", "add", "large.bin")
	r.sandbox(clone, "commit", "-qm", "oversized upload")
	output, err := r.try(clone, "-c", "pack.compression=0", "push", "jailbox-check", "HEAD")
	r.expectRefused(output, err, "pack exceeds maximum allowed size")
}

func TestCheckInheritedInputDeadline(t *testing.T) {
	if service := os.Getenv("RELAY_TEST_STALL"); service != "" {
		state, err := OpenStateLayout(os.Getenv("RELAY_TEST_DIR"))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		err = Transfer(ctx, state.root, forwardproto.CheckRemote, service, os.Stdin, os.Stdout, os.Stderr)
		if ctx.Err() != context.DeadlineExceeded || err == nil {
			t.Fatalf("check returned before timeout or reported success: %v", err)
		}
		wait, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		lock, err := state.CacheLock(wait, IncomingCache, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		view, err := acquireLock(wait, testCachePath(t, state, IncomingCache, "")+".view.lock", unix.LOCK_EX, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		view.Close()
		return
	}
	newRelayFixture(t, ModeHold, false)
	for service, advertisement := range map[string]string{"git-upload-pack": "version 2", "git-receive-pack": "capabilities^{}"} {
		t.Run(service, func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			t.Setenv("RELAY_TEST_STALL", service)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := newRelayCommand(ctx, os.Args[0], "-test.run=^TestCheckInheritedInputDeadline$")
			cmd.Stdin = reader
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), advertisement) {
				t.Fatalf("check did not advertise and release locks with stdin open: %v: %s", err, output)
			}
		})
	}
}

func TestCheckAdvertisement(t *testing.T) {
	const caps = "report-status delete-refs"
	for _, width := range []int{40, 64} {
		zero := strings.Repeat("0", width)
		visible := strings.Repeat("a", width)
		for _, first := range []string{zero + " capabilities^{}", strings.Repeat("b", width) + " .have"} {
			var wire strings.Builder
			writePacket(&wire, first+"\x00"+caps)
			for i := 1; i <= 10000; i++ {
				writePacket(&wire, fmt.Sprintf("%0*x .have", width, i))
			}
			wire.WriteString("0000status")
			for _, tips := range [][]string{nil, {visible}} {
				var out, want strings.Builder
				ad := checkAdvertisement{output: &out, idLength: width, tips: tips}
				data := []byte(wire.String())
				for len(data) > 0 {
					n := min(73, len(data))
					if _, err := ad.Write(data[:n]); err != nil {
						t.Fatal(err)
					}
					data = data[n:]
				}
				ref := zero + " capabilities^{}"
				if tips != nil {
					ref = visible + " .have"
				}
				writePacket(&want, ref+"\x00"+caps)
				want.WriteString("0000status")
				if out.String() != want.String() {
					t.Fatalf("unexpected advertisement: %.200q", out.String())
				}
			}
		}
	}
	id := strings.Repeat("1", 40)
	first := id + " .have\x00" + caps
	for _, lines := range [][]string{nil, {id + " refs/heads/work\x00" + caps}, {id + " capabilities^{}\x00" + caps}, {id + " .have"}, {first, first}, {first, "bad .have"}, {first, id + " refs/heads/main"}, {first, id + " .have\nsecret"}} {
		var wire, out strings.Builder
		for _, line := range lines {
			writePacket(&wire, line)
		}
		writeFlush(&wire)
		ad := checkAdvertisement{output: &out, idLength: 40}
		if _, err := ad.Write([]byte(wire.String())); err == nil || out.Len() != 0 {
			t.Fatalf("accepted %q", lines)
		}
	}
}

func TestCheckFiltersLiveAlternateRefs(t *testing.T) {
	r := startReviewFixture(t, ModeHold, true)
	clone := r.state.ClonePath()
	r.write(clone, "protected", "sandbox change")
	r.sandbox(clone, "commit", "-qam", "unchecked")
	uploaded := r.sandbox(clone, "rev-parse", "HEAD")
	if _, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard); err == nil || !strings.Contains(err.Error(), "read-only path") {
		t.Fatal(err)
	}
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	// A concurrent refresh moved the live ref but has not completed.
	pending := r.advance(r.upstream, "main", "pending")
	r.run(mirror, "fetch", r.upstream, "main:refs/heads/main")
	var out strings.Builder
	if err := Transfer(t.Context(), r.state.root, forwardproto.CheckRemote, "git-receive-pack", strings.NewReader("0000"), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), r.base+" .have") || strings.Contains(out.String(), pending) || strings.Contains(out.String(), uploaded) {
		t.Fatal(out.String())
	}
	m, err := r.state.readActiveManifest()
	if err != nil {
		t.Fatal(err)
	}
	views, release, err := r.state.pinMirrorObjects(t.Context(), m)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	incoming := testCachePath(t, r.state, IncomingCache, "")
	got, err := checkHaves(t.Context(), r.git, incoming, views, []string{pending, uploaded})
	if err != nil || !slices.Equal(got, []string{uploaded}) {
		t.Fatal(got, err)
	}
	output, err := r.try(clone, "push", "jailbox-check", "HEAD")
	r.expectRefused(output, err, "read-only path")
}

// A missing old tree makes a walk below the known branch fail. The
// sandbox supplied this whole branch, so negotiation can stop at its tip.
func TestCheckHavesStopsAtIncomingBranches(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	for _, change := range []string{"first", "second", "third"} {
		r.write(clone, "tracked", change)
		r.sandbox(clone, "commit", "-qam", change)
	}
	incoming := testCachePath(t, r.state, IncomingCache, "")
	r.run(incoming, "-c", "fetch.unpackLimit=1000", "fetch", clone, "HEAD:refs/heads/known")
	tip := r.run(incoming, "rev-parse", "known")
	tree := r.run(incoming, "rev-parse", "known~2^{tree}")
	if err := os.Remove(filepath.Join(incoming, "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	got, err := checkHaves(t.Context(), r.git, incoming, nil, []string{tip})
	if err != nil || !slices.Equal(got, []string{tip}) {
		t.Fatal(got, err)
	}
	// Make the known tip trusted independently of incoming.
	r.run(r.project, "fetch", clone, "HEAD:refs/heads/accepted")
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "next")
	r.sandbox(clone, "-c", "push.negotiate=true", "push", "jailbox-check", "HEAD")
}

func TestCheckWorkLimits(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	var stream strings.Builder
	for i := range 4100 {
		fmt.Fprintf(&stream, "commit refs/heads/long\ncommitter Test <test@example.invalid> %d +0000\ndata 1\nx\n", 1700000000+i)
		if i == 0 {
			fmt.Fprintln(&stream, "from "+r.base)
		}
		fmt.Fprintln(&stream)
	}
	stream.WriteString("commit refs/heads/wide\ncommitter Test <test@example.invalid> 1700000000 +0000\ndata 1\nx\nfrom " + r.base + "\n")
	prefix := strings.Repeat(strings.Repeat("x", 127)+"/", 8)
	for i := range 16384 {
		fmt.Fprintf(&stream, "M 100644 inline %s%d\ndata 1\nx\n", prefix, i)
	}
	cmd := gitCommand(t.Context(), r.git, clone, "", "fast-import", "--quiet")
	cmd.Stdin = strings.NewReader(stream.String())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	r.sandbox(clone, "push", "jailbox-check", "long")
	// Send a distinct pack each time, even when Git retains rejected objects.
	wide2 := r.sandbox(clone, "commit-tree", "wide^{tree}", "-p", "wide", "-m", "same tree")
	for tip, flags := range map[string][]string{"wide": nil, wide2: {"--porcelain", "--quiet"}} {
		output, err := r.try(clone, append(append([]string{"push"}, flags...), "jailbox-check", tip+":refs/heads/wide")...)
		r.expectRefused(output, err, "16 MiB of Git output. Use jailbox review on the host")
	}
	t.Setenv("RELAY_TEST_SLOW_CHECK", "1")
	for _, flags := range [][]string{nil, {"--porcelain", "--quiet"}} {
		r.sandbox(clone, "commit", "--allow-empty", "-qm", "stall")
		output, err := r.try(clone, append(append([]string{"push"}, flags...), "jailbox-check", "HEAD")...)
		r.expectRefused(output, err, "90 seconds. Use jailbox review on the host")
	}
}

func TestLargeHistoryRecords(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	incoming := testCachePath(t, r.state, IncomingCache, "")
	tips := slices.Repeat([]string{r.base}, 200000)
	// Include a view from before the address kind was recorded.
	if err := writeHistoryRecord(mirror, mirrorViewFile, mirrorView{Address: strings.Repeat("a", 64), Tips: tips}); err != nil {
		t.Fatal(err)
	}
	if err := writeHistoryRecord(incoming, checkHistoryFile, checkHistory{Tips: tips}); err != nil {
		t.Fatal(err)
	}
	for directory, name := range map[string]string{mirror: mirrorViewFile, incoming: checkHistoryFile} {
		// The encoded size matters, including JSON escaping.
		err := writeHistoryRecord(directory, name, []string{strings.Repeat("\x00", (64<<20)/6+1)})
		var response strings.Builder
		if err == nil || refuseTransfer(&response, err) == nil || !strings.Contains(response.String(), name+" record exceeds 64 MiB") {
			t.Fatalf("%s: %v %s", name, err, response.String())
		}
	}
	view, err := readMirrorView(mirror)
	if err != nil || view == nil || !slices.Equal(view.Tips, tips) {
		t.Fatalf("previous mirror view unavailable: %v", err)
	}
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	// A deletion needs the history record but no revision walk.
	result := checkPushedHistory(t.Context(), r.state, m, []pushCommand{{RefUpdate: RefUpdate{New: strings.Repeat("0", 40)}}})
	if len(result) != 1 || result[0] != "" {
		t.Fatalf("previous check record unavailable: %v", result)
	}
}

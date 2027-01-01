package gitrelay

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

type relayFixture struct {
	cloneFixture
	upstream  string
	fork      string
	stateHome string
	sshConfig string
	server    string
	state     StateLayout
	base      string
	hostRefs  string
}

const relayTestProjectID = "0123456789ab"

// newRelayFixture launches the relay for a host checkout with two remotes
// on local bare repositories. The clone's remotes reach the production
// transfer through the test executable instead of the forwarding socket.
func newRelayFixture(t *testing.T, mode Mode, projectConfig bool) relayFixture {
	t.Helper()
	r := relayFixture{cloneFixture: newCloneFixture(t)}
	global := isolatedRegistrationConfig(t, r.root)
	t.Setenv("RELAY_TEST_GLOBAL", global)
	r.write(r.project, "protected", "host policy")
	r.run(r.project, "add", "protected")
	r.commit(r.project)
	r.base = r.run(r.project, "rev-parse", "HEAD")
	r.upstream = filepath.Join(r.root, "upstream.git")
	r.fork = filepath.Join(r.root, "fork.git")
	for name, path := range map[string]string{"origin": r.upstream, "fork": r.fork} {
		r.run(r.root, "init", "-q", "--bare", "--initial-branch=main", path)
		r.run(r.project, "remote", "add", name, path)
		r.run(r.project, "push", "-q", name, "main")
	}
	r.run(r.project, "branch", "-q", "--set-upstream-to=origin/main")
	r.stateHome = filepath.Join(r.root, "state")
	relay := filepath.Join(r.stateHome, "jailbox", "projects", relayTestProjectID, "git-relay")
	if err := os.MkdirAll(relay, 0700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(relay)
	check, err := projectidentity.Inspect(dir, r.project)
	if err != nil {
		t.Fatal(err)
	}
	if err = check.Store(t.Context(), dir, r.project, false); err != nil {
		t.Fatal(err)
	}
	if r.state, err = OpenStateLayout(relay); err != nil {
		t.Fatal(err)
	}
	r.server = filepath.Join(r.root, "server")
	if err := os.Mkdir(r.server, 0700); err != nil {
		t.Fatal(err)
	}
	r.sshConfig = filepath.Join(r.root, "ssh_config")
	t.Setenv("RELAY_TEST_DIR", r.state.root)
	if err := PrepareSandboxClone(context.Background(), r.state.root, r.git, r.project, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.relaunch(mode, projectConfig, PushAllow{})
	r.hostRefs = r.run(r.project, "for-each-ref", "--format=%(refname) %(objectname)")
	return r
}

// relaunch prepares the relay as a new launch would, and points the clone's
// remotes at the test transfer.
func (r relayFixture) relaunch(mode Mode, projectConfig bool, allow PushAllow) {
	r.t.Helper()
	self, err := os.Executable()
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(r.sshConfig), "key.pub"), []byte(rand.Text()), 0600); err != nil {
		r.t.Fatal(err)
	}
	settings := LaunchSettings{Mode: mode, ProjectConfig: projectConfig, Allow: allow, ProjectID: relayTestProjectID,
		Container: "fixture", SSHConfig: r.sshConfig, ServerDir: r.server, Core: self,
		Policy: pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"protected"}}}
	if _, _, err := PrepareLaunch(context.Background(), r.state.root, r.git, r.project, settings, io.Discard); err != nil {
		r.t.Fatal(err)
	}
	m, err := r.state.readManifest()
	if err != nil {
		r.t.Fatal(err)
	}
	clone := r.state.ClonePath()
	r.sandbox(clone, "config", "protocol.ext.allow", "always")
	for _, name := range m.Remotes {
		remote := string(name)
		r.sandbox(clone, "config", "remote."+remote+".url", "ext::"+extArgument(self)+" relay-transfer "+extArgument(remote)+" %S")
		r.sandbox(clone, "config", "remote."+remote+".fetch", "+refs/heads/*:refs/remotes/"+remote+"/*")
	}
	r.sandbox(clone, "config", "remote.jailbox-check.url", "ext::"+extArgument(self)+" relay-transfer jailbox-check %S")
	r.sandbox(clone, "config", "remote.jailbox-check.fetch", "+refs/jailbox-none/*:refs/remotes/jailbox-check/*")
	r.sandbox(clone, "config", "remote.jailbox-check.skipDefaultUpdate", "true")
}

// sandbox runs Git as the sandbox would, in the clone.
func (r relayFixture) sandbox(directory string, args ...string) string {
	r.t.Helper()
	output, err := r.try(directory, args...)
	if err != nil {
		r.t.Fatalf("sandbox git %q: %v: %s", args, err, output)
	}
	return strings.TrimSpace(output)
}

func (r relayFixture) try(directory string, args ...string) (string, error) {
	return r.tryContext(context.Background(), directory, args...)
}

func (r relayFixture) tryContext(ctx context.Context, directory string, args ...string) (string, error) {
	args = append([]string{"-c", "user.name=Sandbox", "-c", "user.email=sandbox@example.invalid"}, args...)
	cmd := gitCommand(ctx, r.git, directory, "ext", args...)
	if _, bounded := ctx.Deadline(); bounded {
		cmd.WaitDelay = 2 * time.Second
	}
	output, err := cmd.CombinedOutput()
	if strings.Contains(string(output), r.upstream) || strings.Contains(string(output), r.fork) {
		r.t.Errorf("relay output disclosed a host remote address: %s", output)
	}
	return string(output), err
}

func (r relayFixture) expectAuthenticationUnavailable(forbidden ...string) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := r.tryContext(ctx, r.state.ClonePath(), "fetch", "origin")
	if ctx.Err() != nil || err == nil {
		r.t.Fatalf("unauthenticated fetch did not fail promptly: %v: %s", err, output)
	}
	for _, value := range forbidden {
		if strings.Contains(output, value) {
			r.t.Error("unauthenticated fetch disclosed private connection details")
		}
	}
}

// advance publishes a commit to an upstream repository from elsewhere.
func (r relayFixture) advance(upstream, branch, contents string) string {
	r.t.Helper()
	scratch, err := os.MkdirTemp(r.root, "scratch-")
	if err != nil {
		r.t.Fatal(err)
	}
	r.run(r.root, "clone", "-q", "--branch", branch, upstream, scratch)
	r.write(scratch, "tracked", contents)
	r.run(scratch, "add", "tracked")
	r.commit(scratch)
	r.run(scratch, "push", "-q", "origin", branch)
	return r.run(scratch, "rev-parse", "HEAD")
}

func (r relayFixture) upstreamRef(upstream, ref string) string {
	r.t.Helper()
	output, err := gitCommand(context.Background(), r.git, upstream, "", "rev-parse", "--verify", "--quiet", ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

func (r relayFixture) expectRefused(output string, err error, reason string) {
	r.t.Helper()
	if err == nil || !strings.Contains(output, reason) {
		r.t.Fatalf("expected refusal %q: %v: %s", reason, err, output)
	}
}

func (r relayFixture) expectHostUnchanged() {
	r.t.Helper()
	if got := r.run(r.project, "for-each-ref", "--format=%(refname) %(objectname)"); got != r.hostRefs {
		r.t.Errorf("relay changed host refs:\n%s\nwant:\n%s", got, r.hostRefs)
	}
}

func TestRelayCloneAndSandboxConfiguration(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	if got := r.sandbox(clone, "rev-parse", "refs/remotes/origin/main"); got != r.base {
		t.Errorf("clone tracking branch = %s, want %s", got, r.base)
	}
	if got := r.sandbox(clone, "config", "branch.main.remote"); got != "origin" {
		t.Errorf("clone branch upstream = %q", got)
	}
	data, err := os.ReadFile(filepath.Join(r.server, forwardproto.RelayRemotesFile))
	if err != nil {
		t.Fatal(err)
	}
	var names [][]byte
	if err := json.Unmarshal(data, &names); err != nil || len(names) != 2 ||
		string(names[0]) != "fork" || string(names[1]) != "origin" {
		t.Fatalf("sandbox must receive only the host remote names: %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(r.server, "gitconfig")); !os.IsNotExist(err) {
		t.Errorf("relay still publishes a system Git include: %v", err)
	}
	hook, err := os.ReadFile(filepath.Join(r.state.hooksPath(), "proc-receive"))
	if err != nil || !strings.HasSuffix(string(hook), " service dev git-proc-receive\n") {
		t.Errorf("hook: %q, %v", hook, err)
	}
}

func TestRelayDirectTransfers(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	moved := r.advance(r.upstream, "main", "upstream work")
	r.sandbox(clone, "fetch", "-q", "origin")
	if got := r.sandbox(clone, "rev-parse", "refs/remotes/origin/main"); got != moved {
		t.Fatalf("fetch: origin/main = %s, want %s", got, moved)
	}
	r.sandbox(clone, "pull", "-q", "--ff-only")
	r.sandbox(clone, "checkout", "-q", "-b", "feature")
	r.write(clone, "tracked", "sandbox work")
	r.sandbox(clone, "commit", "-qam", "feature")
	feature := r.sandbox(clone, "rev-parse", "HEAD")
	r.sandbox(clone, "push", "-q", "-u", "origin", "feature")
	if got := r.upstreamRef(r.upstream, "refs/heads/feature"); got != feature {
		t.Fatalf("push -u: upstream feature = %s, want %s", got, feature)
	}
	if got := r.sandbox(clone, "rev-parse", "@{u}"); got != feature {
		t.Errorf("push -u tracking = %s", got)
	}
	r.expectHostUnchanged()

	// Push protection, for a commit created without editing files too.
	r.write(clone, "protected", "sandbox edit")
	r.sandbox(clone, "commit", "-qam", "protected")
	protectedTree := r.sandbox(clone, "rev-parse", "HEAD^{tree}")
	output, err := r.try(clone, "push", "origin", "feature")
	r.expectRefused(output, err, `read-only path "protected"`)
	r.expectRefused(output, err, pathpolicy.RulesFile)
	r.sandbox(clone, "reset", "-q", "--hard", feature)
	sneaky := r.sandbox(clone, "commit-tree", "-p", feature, "-m", "no files edited", protectedTree)
	output, err = r.try(clone, "push", "origin", sneaky+":refs/heads/feature")
	r.expectRefused(output, err, "read-only path")
	if got := r.upstreamRef(r.upstream, "refs/heads/feature"); got != feature {
		t.Errorf("refused push changed upstream: %s", got)
	}

	// Default refusals.
	r.sandbox(clone, "tag", "v1")
	output, err = r.try(clone, "push", "origin", "v1")
	r.expectRefused(output, err, "GIT_RELAY_ALLOW=tags")
	output, err = r.try(clone, "push", "origin", ":feature")
	r.expectRefused(output, err, "GIT_RELAY_ALLOW=delete")
	r.sandbox(clone, "checkout", "-q", "main")
	r.write(clone, "tracked", "rewritten main")
	r.sandbox(clone, "commit", "-q", "--amend", "-am", "rewritten")
	r.run(r.upstream, "config", "receive.denyNonFastForwards", "true")
	output, err = r.try(clone, "push", "--force", "origin", "main")
	r.expectRefused(output, err, "rejected by host remote origin")
	if r.upstreamRef(r.upstream, "refs/heads/main") != moved {
		t.Fatal("server refusal changed main")
	}
	r.run(r.upstream, "config", "receive.denyNonFastForwards", "false")
	r.sandbox(clone, "push", "--force", "origin", "main")
	if r.upstreamRef(r.upstream, "refs/heads/main") != r.sandbox(clone, "rev-parse", "HEAD") {
		t.Fatal("default branch rewrite did not reach server")
	}

	// A stale lease is refused by Git itself; a forced update applies to the
	// value advertised after the refresh.
	r.sandbox(clone, "checkout", "-q", "feature")
	elsewhere := r.advance(r.upstream, "feature", "elsewhere")
	r.write(clone, "tracked", "rewritten feature")
	r.sandbox(clone, "commit", "-q", "--amend", "-am", "rewritten feature")
	rewritten := r.sandbox(clone, "rev-parse", "HEAD")
	output, err = r.try(clone, "push", "--force-with-lease", "origin", "feature")
	r.expectRefused(output, err, "stale info")
	if got := r.upstreamRef(r.upstream, "refs/heads/feature"); got != elsewhere {
		t.Fatalf("stale lease overwrote upstream: %s", got)
	}
	r.sandbox(clone, "push", "-q", "--force", "origin", "feature")
	if got := r.upstreamRef(r.upstream, "refs/heads/feature"); got != rewritten {
		t.Errorf("forced push: upstream feature = %s, want %s", got, rewritten)
	}

	// Several refs: an ordinary push keeps accepted refs, an atomic push
	// publishes nothing when one ref is refused.
	output, err = r.try(clone, "push", "--atomic", "origin", "HEAD:refs/heads/atomic", "HEAD:refs/tags/atomic")
	r.expectRefused(output, err, "GIT_RELAY_ALLOW=tags")
	if got := r.upstreamRef(r.upstream, "refs/heads/atomic"); got != "" {
		t.Errorf("atomic push partly published: %s", got)
	}
	output, err = r.try(clone, "push", "origin", "HEAD:refs/heads/partial", "HEAD:refs/tags/partial")
	r.expectRefused(output, err, "GIT_RELAY_ALLOW=tags")
	if got := r.upstreamRef(r.upstream, "refs/heads/partial"); got != rewritten {
		t.Errorf("accepted ref of a partly refused push: %s", got)
	}

	// A second remote has its own destination.
	r.sandbox(clone, "push", "-q", "fork", "HEAD:refs/heads/fork-work")
	if got := r.upstreamRef(r.fork, "refs/heads/fork-work"); got != rewritten {
		t.Errorf("second remote: %s", got)
	}
	if got := r.upstreamRef(r.upstream, "refs/heads/fork-work"); got != "" {
		t.Error("second remote push reached the first remote")
	}

	// The fixed refusals are lifted only by their GIT_RELAY_ALLOW members.
	r.relaunch(ModeDirect, false, PushAllow{Tags: true, Delete: true})
	r.sandbox(clone, "push", "-q", "origin", "v1", ":partial")
	if r.upstreamRef(r.upstream, "refs/tags/v1") == "" || r.upstreamRef(r.upstream, "refs/heads/partial") != "" {
		t.Error("GIT_RELAY_ALLOW members did not lift their refusals")
	}
	r.expectHostUnchanged()
}

func TestRelayMergePushTrustsOnlyTheDestination(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	scratch := filepath.Join(r.root, "upstream-work")
	r.run(r.root, "clone", "-q", r.upstream, scratch)
	r.write(scratch, "protected", "new upstream policy")
	r.run(scratch, "add", "protected")
	r.commit(scratch)
	upstream := r.run(scratch, "rev-parse", "HEAD")
	r.run(scratch, "push", "-q", "origin", "HEAD:refs/heads/trusted")

	r.sandbox(clone, "fetch", "-q", "origin")
	r.write(clone, "tracked", "sandbox work")
	r.sandbox(clone, "commit", "-qam", "work")
	work := r.sandbox(clone, "rev-parse", "HEAD")
	r.sandbox(clone, "merge", "-q", "--no-ff", "-m", "merge trusted branch", "origin/trusted")
	merge := r.sandbox(clone, "rev-parse", "HEAD")
	const ref = "refs/heads/merged-work"
	output, err := r.try(clone, "push", "fork", "HEAD:"+ref)
	r.expectRefused(output, err, `commit `+upstream[:12]+` changes read-only path "protected"`)
	if tip := r.upstreamRef(r.fork, ref); tip != "" {
		t.Fatalf("push published untrusted history to fork: %s", tip)
	}
	r.sandbox(clone, "push", "-q", "origin", "HEAD:"+ref)
	if tip := r.upstreamRef(r.upstream, ref); tip != merge {
		t.Fatalf("new destination branch = %s, want %s", tip, merge)
	}
	if tip := r.upstreamRef(r.upstream, "refs/heads/main"); tip != r.base {
		t.Fatalf("push changed the default branch: %s", tip)
	}

	r.write(clone, "protected", "new local resolution")
	r.sandbox(clone, "commit", "--amend", "--no-edit", "-qa")
	bad := r.sandbox(clone, "rev-parse", "HEAD")
	output, err = r.try(clone, "push", "origin", "HEAD:refs/heads/refused-merge")
	r.expectRefused(output, err, `commit `+bad[:12]+` changes read-only path "protected" relative to parent `+work)

	r.relaunch(ModeHold, false, PushAllow{})
	const held = "refs/heads/held-merge"
	output, err = r.try(clone, "push", "origin", merge+":"+held)
	r.expectRefused(output, err, "GIT_RELAY=hold refuses pushes")
	if tip := r.upstreamRef(r.upstream, held); tip != "" {
		t.Fatalf("hold mode published a merge: %s", tip)
	}
	r.expectHostUnchanged()
}

func TestRelayHoldRefusesPushes(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	mirror, err := r.state.CachePath(MirrorCache, "origin")
	if err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "fetch", "-q", "origin")
	before := r.run(mirror, "for-each-ref")
	r.write(clone, "tracked", "held work")
	r.sandbox(clone, "commit", "-qam", "held")
	moved := r.advance(r.upstream, "main", "upstream moved")
	output, err := r.try(clone, "push", "origin", "HEAD:refs/heads/held")
	r.expectRefused(output, err, "GIT_RELAY=hold refuses pushes to host remotes; fetch the jailbox remote")
	if got := r.run(mirror, "for-each-ref"); got != before {
		t.Error("hold refusal contacted the upstream or changed the mirror")
	}
	r.sandbox(clone, "fetch", "-q", "origin")
	if got := r.sandbox(clone, "rev-parse", "refs/remotes/origin/main"); got != moved {
		t.Error("fetch failed in hold")
	}
	r.expectHostUnchanged()
}

func TestPushWithoutDefaultBranch(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	r.run(r.upstream, "symbolic-ref", "HEAD", "refs/heads/absent")
	r.sandbox(r.state.ClonePath(), "push", "origin", "HEAD:refs/heads/other")
	if r.upstreamRef(r.upstream, "refs/heads/other") != r.base {
		t.Fatal("push without HEAD failed")
	}
	r.run(r.upstream, "symbolic-ref", "HEAD", "refs/heads/other")
	listing := r.sandbox(r.state.ClonePath(), "ls-remote", "--symref", "origin", "HEAD")
	if !strings.Contains(listing, "ref: refs/heads/other\tHEAD") {
		t.Fatalf("server HEAD missing from fetch advertisement: %s", listing)
	}
}

func TestRelayAddressChecks(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	// A command-running address is refused unless project settings apply.
	r.run(r.project, "remote", "add", "custom", "ext::sh -c false")
	r.relaunch(ModeDirect, false, PushAllow{})
	output, err := r.try(clone, "fetch", "custom")
	r.expectRefused(output, err, "GIT_RELAY_PROJECT_CONFIG=true")
	r.run(r.project, "remote", "remove", "custom")

	// A push address reaching a different repository is refused.
	other := filepath.Join(r.root, "other.git")
	r.run(r.root, "init", "-q", "--bare", "--initial-branch=main", other)
	r.run(r.project, "remote", "set-url", "--push", "origin", other)
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "checkout", "-q", "-b", "separate")
	output, err = r.try(clone, "push", "origin", "separate")
	r.expectRefused(output, err, "push address of host remote origin does not show the same branches")
	if got := r.upstreamRef(other, "refs/heads/separate"); got != "" {
		t.Error("push reached an unverified push address")
	}
	// Branches and tags must match, but a different HEAD is immaterial.
	r.run(other, "fetch", "-q", r.upstream, "+refs/heads/*:refs/heads/*")
	r.run(other, "symbolic-ref", "HEAD", "refs/heads/absent")
	r.sandbox(clone, "push", "origin", "HEAD:refs/heads/without-head")
	if r.upstreamRef(other, "refs/heads/without-head") != r.base {
		t.Fatal("different HEAD blocked matching push destination")
	}
	// A different spelling of the same repository is accepted.
	r.run(r.project, "remote", "set-url", "--push", "origin", "file://"+r.upstream)
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "push", "-q", "origin", "separate")
	if got := r.upstreamRef(r.upstream, "refs/heads/separate"); got != r.base {
		t.Errorf("separate push address: %s", got)
	}
	// An effective push URL must not be rewritten a second time just
	// because the relay lists its refs before publication.
	global := os.Getenv("RELAY_TEST_GLOBAL")
	r.run(r.root, "config", "--file", global, "url.file://"+r.upstream+".insteadOf", "publish:")
	r.run(r.root, "config", "--file", global, "url.file://"+other+".insteadOf", "file://"+r.upstream)
	r.run(r.project, "remote", "set-url", "--push", "origin", "publish:")
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/rewritten-separate")
	if got := r.upstreamRef(r.upstream, "refs/heads/rewritten-separate"); got != r.base {
		t.Error("separate destination was reinterpreted during verification")
	}
}

func TestRelayProjectSettings(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	clone := r.state.ClonePath()
	// A directory-conditional rewrite applies only in the host checkout.
	conditional := filepath.Join(r.root, "conditional-config")
	r.run(r.root, "config", "--file", conditional, "url."+r.upstream+".insteadOf", "hosted:")
	global := os.Getenv("RELAY_TEST_GLOBAL")
	r.run(r.root, "config", "--file", global, "includeIf.gitdir:"+r.project+"/.path", conditional)
	r.run(r.project, "remote", "add", "hosted", "hosted:")
	// A project hooks path, as husky sets, must never run.
	hooks := filepath.Join(r.project, ".hooks")
	if err := os.Mkdir(hooks, 0755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(r.root, "project-hook-ran")
	if err := os.WriteFile(filepath.Join(hooks, "pre-push"), []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	r.run(r.project, "config", "core.hooksPath", ".hooks")
	r.relaunch(ModeDirect, false, PushAllow{})
	output, err := r.try(clone, "fetch", "hosted")
	r.expectRefused(output, err, "could not")
	r.relaunch(ModeDirect, true, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "hosted")
	if got := r.sandbox(clone, "rev-parse", "refs/remotes/hosted/main"); got != r.base {
		t.Errorf("project settings fetch: %s", got)
	}
	r.sandbox(clone, "push", "-q", "hosted", "HEAD:refs/heads/through-settings")
	if got := r.upstreamRef(r.upstream, "refs/heads/through-settings"); got != r.base {
		t.Errorf("project settings push: %s", got)
	}
	expectMissing(t, marker)
}

func TestConnectionSettingScope(t *testing.T) {
	for key, want := range map[string]bool{
		"http.extraheader": true, "credential.https://example.com.helper": true, "url.x.insteadof": true,
		"core.sshcommand": true, "core.askpass": true, "core.gitproxy": true, "core.hookspath": false,
		"remote.origin.url": false, "remote.origin.pushurl": false, "remote.origin.proxy": true,
		"remote.origin.proxyauthmethod": true, "remote.origin.vcs": true, "remote.origin.uploadpack": true,
		"remote.origin.receivepack": true, "remote.origin.serveroption": true, "remote.origin.fetch": false,
		"remote.other.url": false, "remote.origin.tagopt": false, "push.followtags": false, "remote.team.origin.url": false,
		"ssh.variant": true, "protocol.ext.allow": true, "http.fixture.unfamiliar": true,
	} {
		if got := hostinputs.ConnectionSetting(key, "origin"); got != want {
			t.Errorf("hostinputs.ConnectionSetting(%q) = %t", key, got)
		}
	}
	for url, want := range map[string]transportClass{
		"https://example.com/r.git": transportNative, "git@example.com:r.git": transportNative, "ssh://h/r": transportNative,
		"git://h/r": transportNative, "/srv/r.git": transportLocal, "../r": transportLocal, "file:///srv/r": transportLocal,
		"ext::sh -c x": transportCustom, "persistent-https://h/r": transportCustom, "hg::https://h/r": transportCustom,
	} {
		if got := classifyURL(url); got != want {
			t.Errorf("classifyURL(%q) = %d, want %d", url, got, want)
		}
	}
}

func TestPorcelainOutcomes(t *testing.T) {
	outcomes := parsePorcelain("To https://user:secret@example.com/r.git\n" +
		" \t0123:refs/heads/a\t1..2\n" +
		"!\t0123:refs/heads/b\t[rejected] (stale info)\n" +
		"!\t0123:refs/heads/c\t[remote rejected] (protected branch hook declined)\n" +
		"!\t0123:refs/heads/d\t[rejected] (unexpected text)\n" +
		"-\t:refs/heads/e\t[deleted]\n" +
		"!\t0123:refs/heads/f\t[remote failure] (remote failed to report status)\n" +
		"*\t0123:refs/heads/g\t[new branch]")
	if !outcomes["refs/heads/a"].ok || !outcomes["refs/heads/e"].ok {
		t.Error("accepted refs")
	}
	if got := outcomes["refs/heads/b"]; got.ok || got.remoteRejected || got.reason != "stale info" {
		t.Errorf("local rejection: %#v", got)
	}
	if got := outcomes["refs/heads/c"]; !got.remoteRejected || got.reason != "protected branch hook declined" {
		t.Errorf("remote rejection: %#v", got)
	}
	if got := outcomes["refs/heads/d"]; got.reason != "rejected" {
		t.Errorf("unrecognized local reason forwarded: %#v", got)
	}
	for _, ref := range []string{"refs/heads/f", "refs/heads/g"} {
		if got, ok := outcomes[ref]; ok {
			t.Errorf("unconfirmed outcome for %s: %#v", ref, got)
		}
	}
}

// The local destination advertises refs normally, receives the push and
// changes its refs. Drop its reply before Git can print any push status.
func receiveWithoutReport(git, destination string) error {
	cmd := exec.Command(git, "receive-pack", destination)
	cmd.Stdin = os.Stdin
	output, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	reader := pktReader{output}
	for {
		line, flush, err := reader.read()
		if err != nil {
			return err
		}
		if flush {
			if err := writeFlush(os.Stdout); err != nil {
				return err
			}
			break
		}
		if err := writePacket(os.Stdout, line); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, output); err != nil {
		return err
	}
	return cmd.Wait()
}

func TestPushWithoutReportCanHavePublished(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, true)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(r.root, "receive-without-report")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", r.root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RELAY_TEST_GIT", r.git)
	r.run(r.project, "config", "remote.origin.receivepack", "receive-without-report")
	r.relaunch(ModeDirect, true, PushAllow{})
	const ref = "refs/heads/applied"
	output, err := r.try(r.state.ClonePath(), "push", "origin", "HEAD:"+ref)
	r.expectRefused(output, err, "the push outcome for host remote origin is unknown")
	if tip := r.upstreamRef(r.upstream, ref); tip != r.base {
		t.Fatalf("destination tip = %q, want %q", tip, r.base)
	}
}

// A disposable cache can be lost without affecting the persistent clone or
// requiring a new launch to restore its remote configuration.
func TestRelayMissingMirrorRecovery(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	if err := os.RemoveAll(mirror); err != nil {
		t.Fatal(err)
	}
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "-q", "origin")
	if tip := r.sandbox(clone, "rev-parse", "refs/remotes/origin/main"); tip != r.base {
		t.Errorf("recovered mirror tip = %s, want %s", tip, r.base)
	}
	r.expectHostUnchanged()
}

// The host may advance while the sandbox continues from the original
// checkout. Its shared ancestors are still existing destination history.
func TestReviewHistoryAfterHostAdvance(t *testing.T) {
	f := newCloneFixture(t)
	ctx := context.Background()
	f.write(f.project, "protected", "original host policy")
	f.run(f.project, "add", "protected")
	f.commit(f.project)
	previous := f.run(f.project, "rev-parse", "HEAD")
	state := testStateLayout(t, f.root)
	incoming := testCachePath(t, state, IncomingCache, "")
	if err := CreateBareRepository(ctx, f.git, f.checkout(f.project), incoming, ""); err != nil {
		t.Fatal(err)
	}
	f.run(incoming, "fetch", "--no-tags", f.project, "refs/heads/main:refs/heads/main")
	f.write(f.project, "tracked", "new host work")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	history, objects, err := trustedReviewHistory(ctx, f.git, f.project, "jailbox", nil)
	if err != nil {
		t.Fatal(err)
	}
	comparisons, err := CheckHistory(withObjectDirectories(ctx, objects), f.git, incoming, previous, history, pathpolicy.PathPolicy{
		RootWritable: true, ReadOnly: []string{"protected"},
	}, nil)
	if err != nil || len(comparisons) != 0 {
		t.Fatalf("existing host history was rechecked: %v, %v", comparisons, err)
	}
}

func TestRelativeLocalRemoteAndUserRewrite(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	// A genuine host-relative local path and a path-like user URL alias
	// must both retain Git's normal interpretation.
	r.run(r.project, "remote", "set-url", "origin", "../upstream.git")
	global := os.Getenv("RELAY_TEST_GLOBAL")
	r.run(r.root, "config", "--file", global, "url."+r.fork+".insteadOf", "fixture/fork")
	r.run(r.project, "remote", "set-url", "fork", "fixture/fork")
	r.relaunch(ModeDirect, false, PushAllow{})
	clone := r.state.ClonePath()
	for _, remote := range []string{"origin", "fork"} {
		r.sandbox(clone, "fetch", "-q", remote)
		r.sandbox(clone, "push", "-q", remote, "HEAD:refs/heads/relative-work")
	}
	for _, target := range []string{r.upstream, r.fork} {
		if got := r.upstreamRef(target, "refs/heads/relative-work"); got != r.base {
			t.Errorf("relative/re-written address did not reach its intended repository")
		}
	}
}

func TestLaunchSerializesWithHostReview(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	lock, err := r.state.CacheLock(context.Background(), ServedCache, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	settings := LaunchSettings{Mode: ModeHold, ProjectID: relayTestProjectID,
		Container: "fixture", SSHConfig: r.sshConfig, ServerDir: r.server, Core: self,
		Policy: pathpolicy.PathPolicy{RootWritable: true}}
	if _, _, err := PrepareLaunch(ctx, r.state.root, r.git, r.project, settings, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("launch did not wait for review operation: %v", err)
	}
	m, err := r.state.readManifest()
	if err != nil || m.Mode != ModeDirect {
		t.Fatalf("waiting launch changed existing manifest: %v", err)
	}
}

func TestLocalDestinationRejectionIsBounded(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	hook := filepath.Join(r.upstream, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho local-fixture-detail >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := r.try(r.state.ClonePath(), "push", "origin", "HEAD:refs/heads/refused-local")
	r.expectRefused(output, err, "rejected by host remote origin")
	if strings.Contains(output, "local-fixture-detail") || strings.Contains(output, "pre-receive hook declined") {
		t.Error("local-path destination details reached sandbox diagnostics")
	}
}

func TestLaunchEnvironmentConnectionSettings(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	environ := []string{
		"PATH=" + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_COUNT=3", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=X-Fixture: launch",
		"GIT_CONFIG_KEY_1=core.hooksPath", "GIT_CONFIG_VALUE_1=ignored",
		"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=",
	}
	settings, err := commandSettings(context.Background(), r.git, mirror, "origin", environ)
	if err != nil || len(settings) != 2 || settings[0] != ([2]string{"http.extraheader", "X-Fixture: launch"}) ||
		settings[1] != ([2]string{"credential.helper", ""}) {
		t.Fatalf("unexpected setting replay: %v", err)
	}
}

// The explicit host opt-in supports a host-configured transfer helper for
// the same controlled repository, without trusting its rejection text.
func TestOptInCustomTransport(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, true)
	r.run(r.project, "config", "protocol.ext.allow", "always")
	// A local fixture helper stands in for an independent destination.
	// Give its server process its own hooks, just as a real server has.
	r.run(r.project, "remote", "add", "custom", "ext::"+extArgument(r.git)+" -c "+
		extArgument("core.hooksPath="+filepath.Join(r.upstream, "hooks"))+" %s "+extArgument(r.upstream))
	r.relaunch(ModeDirect, true, PushAllow{})
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "-q", "custom")
	r.sandbox(clone, "push", "-q", "custom", "HEAD:refs/heads/custom-work")
	if got := r.upstreamRef(r.upstream, "refs/heads/custom-work"); got != r.base {
		t.Error("opt-in custom transport did not publish to the configured destination")
	}
	hook := filepath.Join(r.upstream, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho custom-fixture-detail >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := r.try(clone, "push", "custom", "HEAD:refs/heads/refused-custom")
	r.expectRefused(output, err, "rejected by host remote custom")
	if strings.Contains(output, "custom-fixture-detail") || strings.Contains(output, "pre-receive hook declined") {
		t.Error("custom destination details reached sandbox diagnostics")
	}
}

func TestLargeLaunchEnvironmentPush(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	// Each entry fits the per-string limit, but the full environment
	// exceeds it. The hook must not collapse it into one exec string.
	for _, key := range []string{"FIXTURE_ENV_A", "FIXTURE_ENV_B", "FIXTURE_ENV_C", "FIXTURE_ENV_D"} {
		t.Setenv(key, strings.Repeat("x", 40*1024))
	}
	r.sandbox(r.state.ClonePath(), "push", "-q", "origin", "HEAD:refs/heads/large-environment")
	if got := r.upstreamRef(r.upstream, "refs/heads/large-environment"); got != r.base {
		t.Fatal("push with large launch environment did not publish")
	}
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	m, err := r.state.readActiveManifest()
	if err != nil {
		t.Fatal(err)
	}
	snapshotPath := m.hookPath(mirror)
	expectMissing(t, snapshotPath)
	r.sandbox(r.state.ClonePath(), "tag", "env-test")
	output, err := r.try(r.state.ClonePath(), "push", "origin", "env-test")
	r.expectRefused(output, err, "GIT_RELAY_ALLOW=tags")
	expectMissing(t, snapshotPath)
	// A killed operation cannot run its defer. The next mirror owner
	// removes that abandoned private data before using the cache.
	if err := os.WriteFile(snapshotPath, []byte("abandoned fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	r.sandbox(r.state.ClonePath(), "fetch", "-q", "origin")
	expectMissing(t, snapshotPath)
}

func TestOversizedProjectConnectionSettingIsNamed(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, true)
	config := filepath.Join(r.project, ".git", "config")
	file, err := os.OpenFile(config, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	// A file-based setting can exceed the per-string exec limit, even
	// though the host's Git config reader can still parse it normally.
	if _, err := file.WriteString("\n[http]\n\textraHeader = X-Fixture: " + strings.Repeat("x", 32*os.Getpagesize()+256*1024) + "\n"); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	_, err = newUpstream(context.Background(), m, r.state.hooksPath(), mirror, "origin", os.Environ())
	if err == nil || !strings.Contains(err.Error(), "http.extraheader") || strings.Contains(err.Error(), "X-Fixture:") {
		t.Fatalf("expected named setting refusal without its value: %v", err)
	}
}

func TestReplayLimitDiagnosticNamesSettingsWithoutValues(t *testing.T) {
	u := upstream{remote: "origin", env: []string{
		"GIT_CONFIG_KEY_0=http.https://fixture.invalid.extraheader",
		"GIT_CONFIG_VALUE_0=fixture-sensitive-value",
		"GIT_CONFIG_KEY_1=credential.helper",
	}}
	message := u.replayLimitError().Error()
	if !strings.Contains(message, "http.<scope>.extraheader") || !strings.Contains(message, "credential.helper") ||
		strings.Contains(message, "fixture.invalid") || strings.Contains(message, "fixture-sensitive-value") {
		t.Fatal("aggregate replay diagnostic did not preserve the setting-name boundary")
	}
}

func TestHookEnvironmentPreservesBytes(t *testing.T) {
	mirror := t.TempDir()
	snapshot := hookUpstream{
		Dir:      []byte(mirror),
		Env:      [][]byte{[]byte("FIXTURE_VALUE=\xff")},
		FetchURL: []byte("fixture:fetch\xff"),
		PushURL:  []byte("fixture:push\xff"),
	}
	if err := writeHookEnvironment(filepath.Join(mirror, hookEnvironmentFile), snapshot); err != nil {
		t.Fatal(err)
	}
	read, err := hookEnvironment(filepath.Join(mirror, hookEnvironmentFile))
	if err != nil || string(read.Env[0]) != string(snapshot.Env[0]) ||
		string(read.FetchURL) != string(snapshot.FetchURL) || string(read.PushURL) != string(snapshot.PushURL) {
		t.Fatal("private hook snapshot changed configuration bytes")
	}
}

func TestScopeRequiresActiveSession(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	scope := func() (string, error) { return Scope(t.Context(), r.git, r.project, false, "direct", r.state.root) }
	current, err := scope()
	if err != nil || len(current) != 64 {
		t.Fatal(current, err)
	}
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.RemoveAll(m.sessionDir()); err != nil {
		t.Fatal(err)
	}
	if _, err = scope(); err == nil {
		t.Fatal("retained launch authorized without session")
	}
}

func TestDirectDeletionLease(t *testing.T) {
	for _, atomic := range []bool{false, true} {
		name := "independent"
		if atomic {
			name = "atomic"
		}
		t.Run(name, func(t *testing.T) {
			r := newRelayFixture(t, ModeDirect, false)
			r.relaunch(ModeDirect, false, PushAllow{Delete: true, Tags: true})
			clone := r.state.ClonePath()
			newTip := r.advance(r.upstream, "main", "new tip")
			stale := []string{"refs/heads/moved", "refs/tags/moved"}
			stable := []string{"refs/heads/old", "refs/tags/old"}
			args := []string{"push", "--porcelain"}
			if atomic {
				args = append(args, "--atomic")
			}
			const created = "refs/heads/independent"
			args = append(args, "origin", "refs/heads/main:"+created, "+refs/heads/main:refs/heads/main")
			for _, ref := range append(stale, stable...) {
				r.run(r.upstream, "update-ref", ref, r.base)
				args = append(args, ":"+ref)
			}
			if err := os.MkdirAll(filepath.Join(clone, ".git", "hooks"), 0700); err != nil {
				t.Fatal(err)
			}
			ready, release := gateScript(t, r, filepath.Join(clone, ".git", "hooks", "pre-push"), "exit 0")
			defer release()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			op := startFixtureOperation(t, r, gitCommand(ctx, r.git, clone, "ext", args...))
			op.waitFor(t, ctx, "sandbox pre-push", func() bool { _, err := os.Stat(ready); return err == nil })
			newer := r.advance(r.upstream, "main", "intervening default branch work")
			for _, ref := range stale {
				r.run(r.upstream, "update-ref", ref, newTip)
			}
			release()
			select {
			case <-op.done:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			output := op.output(t)
			if op.err == nil {
				t.Errorf("stale deletions succeeded: %s", output)
			}
			// Read the client's porcelain and the actual server refs independently.
			tips := map[string]string{}
			for line := range strings.Lines(r.run(r.upstream, "for-each-ref", "--format=%(refname) %(objectname)")) {
				fields := strings.Fields(line)
				tips[fields[0]] = fields[1]
			}
			if tips["refs/heads/main"] != newer || !strings.Contains(output, "!\trefs/heads/main:refs/heads/main\t") {
				t.Errorf("stale forced update: %s", output)
			}
			check := func(ref, want, flag string) {
				t.Helper()
				if tips[ref] != want || !strings.Contains(output, flag+"\t:"+ref+"\t") {
					t.Errorf("wrong deletion result for %s (tip %q): %s", ref, tips[ref], output)
				}
			}
			for _, ref := range stale {
				check(ref, newTip, "!")
			}
			for _, ref := range stable {
				if atomic {
					check(ref, r.base, "!")
				} else {
					check(ref, "", "-")
				}
			}
			want, flag := r.base, "*"
			if atomic {
				want, flag = "", "!"
			}
			if tips[created] != want || !strings.Contains(output, flag+"\trefs/heads/main:"+created+"\t") {
				t.Errorf("wrong independent update result: %s", output)
			}
		})
	}
}

func TestReplacedProjectBlocksGit(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	dir := filepath.Dir(r.state.root)
	path := filepath.Join(dir, projectidentity.File)
	check := func() {
		t.Helper()
		for _, remote := range []string{"origin", forwardproto.CheckRemote} {
			for _, service := range []string{"git-upload-pack", "git-receive-pack"} {
				var out strings.Builder
				if err := Transfer(t.Context(), r.state.root, remote, service, strings.NewReader(""), &out, io.Discard); err == nil || !strings.Contains(out.String(), "Run 'jailbox' first") {
					t.Fatalf("%s %s: %v %s", remote, service, err, out.String())
				}
			}
		}
		review := reviewProject{r.state.root, r.project}
		_, prepare := review.prepare(t.Context(), "main", io.Discard)
		apply := review.apply(t.Context(), ReviewRequest{}, io.Discard)
		fetch := RunReviewHelper(t.Context(), []string{"jailbox", relayTestProjectID}, r.project, r.stateHome, strings.NewReader("capabilities\n"), io.Discard, io.Discard)
		for _, err := range []error{prepare, apply, fetch} {
			if err == nil || !strings.Contains(err.Error(), "Run 'jailbox' first") {
				t.Fatalf("expected project refusal, got %v", err)
			}
		}
	}
	if err := os.Rename(r.project, r.project+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.project, 0700); err != nil {
		t.Fatal(err)
	}
	check()
	if err := os.Remove(r.project); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(r.project+".old", r.project); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	check()
	c, err := projectidentity.Inspect(dir, r.project)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store(t.Context(), dir, r.project, true); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestReplacementReviewRegistration(t *testing.T) {
	emptyPodman(t)
	r := newRelayFixture(t, ModeHold, false)
	ctx := t.Context()
	if err := os.Rename(r.project, r.project+".old"); err != nil {
		t.Fatal(err)
	}
	r.run(r.root, "clone", "-q", r.upstream, r.project)
	dir := filepath.Dir(r.state.root)
	c, err := projectidentity.Inspect(dir, r.project)
	if err != nil || !c.Changed {
		t.Fatal("replacement not detected", err)
	}
	if _, err := RestoreReview(ctx, r.state.root, r.git, r.project, relayTestProjectID, io.Discard); err == nil {
		t.Fatal("registered a replacement without confirmation")
	}
	if err := c.Store(ctx, dir, r.project, true); err != nil {
		t.Fatal(err)
	}
	restore := func() Registration {
		t.Helper()
		reg, err := RestoreReview(ctx, r.state.root, r.git, r.project, relayTestProjectID, io.Discard)
		if err != nil || !reg.Created {
			t.Fatal("registration failed", err)
		}
		return reg
	}
	if err := restore().Rollback(ctx, r.state.root, r.git, r.project, io.Discard); err != nil {
		t.Fatal(err)
	}
	if got := r.run(r.project, "remote"); got != "origin" {
		t.Fatal("unexpected remotes after rollback", got)
	}
	restore()
	installReviewHelper(t, r)
	fakeSSH(t, r.root, r.git, r.state.ClonePath())
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fetch := func() (string, error) {
		data, err := gitCommand(ctx, r.git, r.project, "jailbox", "fetch", "jailbox").CombinedOutput()
		return string(data), err
	}
	if output, err := fetch(); err == nil || !strings.Contains(output, "Run 'jailbox' first") {
		t.Fatalf("pending registration: %v %s", err, output)
	}
	c, err = projectidentity.Inspect(dir, r.project)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Store(ctx, dir, r.project, false); err != nil {
		t.Fatal(err)
	}
	if output, err := fetch(); err != nil {
		t.Fatalf("restored registration: %v %s", err, output)
	}
	if got := r.run(r.project, "rev-parse", "refs/remotes/jailbox/main"); got != r.base {
		t.Fatal("unexpected fetched branch", got)
	}
}

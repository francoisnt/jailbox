package gitrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReviewReceiptPersistenceAndOwnership(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	state := testStateLayout(t, f.root)
	ctx := context.Background()
	if receipt, err := state.ReadReviewReceipt(); receipt != nil || err != nil {
		t.Fatalf("absent receipt: %#v, %v", receipt, err)
	}
	remote, err := IdentifyReviewRemote(ctx, f.git, f.project, "0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	registration, err := RegisterReviewRemote(ctx, f.git, f.project, remote)
	if err != nil || !registration.Available {
		t.Fatalf("registration: %#v, %v", registration, err)
	}
	if err := state.RecordReviewRegistration(f.project, registration); err != nil {
		t.Fatal(err)
	}
	if err := state.RecordReviewRegistration(f.project, registration); err != nil {
		t.Fatalf("repeated registration: %v", err)
	}
	want := &ReviewReceipt{Project: []byte(f.project), Name: []byte(remote.Name), Address: remote.Address}
	if receipt, err := state.ReadReviewReceipt(); err != nil || !reflect.DeepEqual(receipt, want) {
		t.Fatalf("receipt: %#v, %v; want %#v", receipt, err, want)
	}
	path := filepath.Join(state.root, reviewReceiptFile)
	if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("receipt is not private: %v, %v", info, err)
	}
	changed := registration
	changed.Remote.Address = "jailbox::abcdef012345"
	if err := state.RecordReviewRegistration(f.project, changed); err == nil {
		t.Fatal("existing receipt was replaced")
	}
	receipt, err := state.ReadReviewReceipt()
	if err != nil || !reflect.DeepEqual(receipt, want) {
		t.Fatalf("original receipt was not preserved: %#v, %v", receipt, err)
	}
	emptyPodman(t)
	removed, err := RemoveReviewRemote(ctx, f.git, string(receipt.Project), receipt.Remote())
	if err != nil || !removed {
		t.Fatalf("owned registration cleanup: %t, %v", removed, err)
	}
}

func TestReviewReceiptRefusesUnsafeOrDamagedState(t *testing.T) {
	state := testStateLayout(t, t.TempDir())
	registration := Registration{Remote: ReviewRemote{"jailbox-\xff", "jailbox::0123456789ab"}, Available: true}
	project := "/disposable/\xff"
	if err := state.RecordReviewRegistration(project, registration); err != nil {
		t.Fatal(err)
	}
	receipt, err := state.ReadReviewReceipt()
	if err != nil || string(receipt.Project) != project || receipt.Remote() != registration.Remote {
		t.Fatalf("receipt changed filename bytes: %#v, %v", receipt, err)
	}
	path := filepath.Join(state.root, reviewReceiptFile)
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if receipt, err := state.ReadReviewReceipt(); err == nil || receipt != nil {
		t.Fatal("public receipt accepted")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	if receipt, err := state.ReadReviewReceipt(); err == nil || receipt != nil {
		t.Fatal("damaged receipt treated as an absent registration")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(state.root, "other-file")
	if err := os.WriteFile(target, []byte("preserve"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if receipt, err := state.ReadReviewReceipt(); err == nil || receipt != nil {
		t.Fatal("symlink receipt accepted")
	}
	if err := state.RecordReviewRegistration(project, registration); err == nil {
		t.Fatal("symlink receipt was overwritten")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "preserve" {
		t.Fatalf("unrelated target changed: %q, %v", data, err)
	}
}

// A launch interrupted immediately after remote creation must leave enough
// ownership information for clean/rollback, even before verification returns.
func TestReviewRegistrationIntentBeforeMutation(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	state := testStateLayout(t, f.root)
	ctx := context.Background()
	remote, err := IdentifyReviewRemote(ctx, f.git, f.project, "0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	called := false
	_, err = registerReviewRemote(ctx, f.git, f.project, remote, func() error {
		exists, _, err := remoteInventory(ctx, f.git, f.project, remote.Name)
		if err != nil || exists {
			t.Fatalf("receipt must precede mutation: %t, %v", exists, err)
		}
		called = true
		return state.recordReviewReceipt(f.project, remote)
	})
	if err != nil || !called {
		t.Fatalf("registration intent: %t, %v", called, err)
	}
	// Do not perform the post-registration receipt write.
	emptyPodman(t)
	if err := RemoveReview(ctx, state.root, f.git, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	exists, _, err := remoteInventory(ctx, f.git, f.project, remote.Name)
	if err != nil || exists {
		t.Fatalf("interrupted registration survived cleanup: %t, %v", exists, err)
	}
}
func emptyPodman(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(`#!/bin/sh
case "$1" in
 ps) printf '%s\n' "$TEST_CONTAINERS" ;;
 container) printf '%s\n' "$TEST_INSPECT" ;;
 *) exit 125 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TEST_CONTAINERS", "[]")
}

func writableMount(t *testing.T, kind, path string) {
	id := strings.Repeat("a", 64)
	t.Setenv("TEST_CONTAINERS", `[{"Id":"`+id+`","State":"running"}]`)
	source, _ := json.Marshal(path)
	t.Setenv("TEST_INSPECT", `[{"Id":"`+id+`","Mounts":[{"Type":"`+kind+`","Source":`+string(source)+`,"RW":true}]}]`)
}

type confirmation func()

func (confirm confirmation) Read(b []byte) (int, error) {
	confirm()
	return copy(b, "yes\n"), io.EOF
}

func TestRemovalChecksCurrentRegistrationAndMounts(t *testing.T) {
	for _, change := range []string{"registration", "direct", "linked", "unknown", "safe", "vm-volume", "overlap", "missing-bind"} {
		t.Run(change, func(t *testing.T) {
			f := newCloneFixture(t)
			isolatedRegistrationConfig(t, f.root)
			emptyPodman(t)
			project := f.project
			if change == "linked" {
				project = filepath.Join(f.root, "linked")
				f.run(f.project, "worktree", "add", "-qb", "linked", project)
			}
			id := "0123456789ab"
			relay := filepath.Join(f.root, "jailbox", "projects", id, "git-relay")
			if err := os.MkdirAll(relay, 0700); err != nil {
				t.Fatal(err)
			}
			state, err := OpenStateLayout(relay)
			if err != nil {
				t.Fatal(err)
			}
			reg, err := state.registerReview(t.Context(), f.git, project, id, io.Discard)
			if err != nil || !reg.Created {
				t.Fatal(reg, err)
			}
			confirm := confirmation(func() {
				switch change {
				case "registration":
					if err := state.forgetReviewRegistration(); err != nil {
						t.Fatal(err)
					}
					if err := state.recordReviewReceipt(project, ReviewRemote{"jailbox-new", reg.Remote.Address}); err != nil {
						t.Fatal(err)
					}
				case "direct", "linked":
					writableMount(t, "bind", f.project)
				case "unknown":
					t.Setenv("TEST_CONTAINERS", "")
				case "vm-volume":
					writableMount(t, "volume", filepath.Join(f.root, "vm", "_data"))
				case "overlap":
					writableMount(t, "volume", filepath.Join(f.project, "vm", "_data"))
				case "missing-bind":
					writableMount(t, "bind", filepath.Join(f.root, "missing"))
				case "safe":
					if err := os.Mkdir(state.ClonePath(), 0700); err != nil {
						t.Fatal(err)
					}
					writableMount(t, "bind", state.ClonePath())
				}
			})
			var out bytes.Buffer
			if err := UninstallReviews(t.Context(), f.root, f.git, confirm, &out); err != nil {
				t.Fatal(err)
			}
			exists, _, err := remoteInventory(t.Context(), f.git, project, reg.Remote.Name)
			receipt, readErr := state.ReadReviewReceipt()
			want := change != "safe" && change != "vm-volume"
			_, warning, warned := strings.Cut(out.String(), "Warning:")
			if change == "missing-bind" && !strings.Contains(warning, "could not resolve writable Podman mount") {
				t.Fatal(out.String())
			}
			if (change == "direct" || change == "linked" || change == "overlap") && !strings.Contains(warning, "a container can write") {
				t.Fatal(out.String())
			}
			if err != nil || readErr != nil || exists != want || (receipt != nil) != want || warned != want || want && !strings.Contains(warning, project) {
				t.Fatal(out.String(), exists, receipt, err, readErr)
			}
		})
	}
}

func TestCleanupRefusesConfiguredHooksAcrossRegistrations(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	emptyPodman(t)
	state := testStateLayout(t, f.root)
	id := "0123456789ab"
	old := ReviewRemote{"jailbox-old", "jailbox::" + id}
	f.run(f.project, "remote", "add", old.Name, old.Address)
	if err := state.recordReviewReceipt(f.project, old); err != nil {
		t.Fatal(err)
	}
	// The direct launch may predate any receipt. Even after state deletion
	// and a fresh registration the effective settings must be checked.
	f.run(f.project, "config", "hook.unsafe.command", "exit 1")
	f.run(f.project, "config", "hook.unsafe.event", "reference-transaction")
	for range 2 {
		var out bytes.Buffer
		reg, err := state.registerReview(t.Context(), f.git, f.project, id, &out)
		reg.FinishRegistration(t.Context(), state.root, f.git, &out)
		if err != nil || !reg.Available || reg.Remote.Name != "jailbox" || reg.Created && !strings.Contains(out.String(), "jailbox-old") {
			t.Fatal(reg, err, out.String())
		}
		if err := RemoveReview(t.Context(), state.root, f.git, true, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "defines hooks") || f.run(f.project, "remote") != "jailbox\njailbox-old" {
			t.Fatal(out.String())
		}
		if err := state.forgetReviewRegistration(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCleanupRefusesLocalIncludes(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	emptyPodman(t)
	remote := ReviewRemote{"jailbox", "jailbox::0123456789ab"}
	f.run(f.project, "remote", "add", remote.Name, remote.Address)
	f.run(f.project, "config", "include.path", filepath.Join(f.root, "mutable"))
	if removed, err := RemoveReviewRemote(t.Context(), f.git, f.project, remote); removed || err == nil || !strings.Contains(err.Error(), "include another file") {
		t.Fatal(removed, err)
	}
	if f.run(f.project, "remote") != remote.Name {
		t.Fatal("removed remote despite local include")
	}
}

func TestFailedReviewRemovalPreservesReceipt(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	emptyPodman(t)
	state := testStateLayout(t, f.root)
	reg, err := state.registerReview(t.Context(), f.git, f.project, "0123456789ab", io.Discard)
	if err != nil || !reg.Created {
		t.Fatal(reg, err)
	}
	f.write(f.project, ".git/config.lock", "locked")
	if err := RemoveReview(t.Context(), state.root, f.git, true, io.Discard); err == nil {
		t.Fatal("ignored failed Git mutation")
	}
	receipt, err := state.ReadReviewReceipt()
	if err != nil || receipt == nil || receipt.Remote() != reg.Remote {
		t.Fatal(receipt, err)
	}
}

func TestCancelDuringMountInspectionPreservesReview(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	state := testStateLayout(t, f.root)
	reg, err := state.registerReview(t.Context(), f.git, f.project, "0123456789ab", io.Discard)
	if err != nil || !reg.Created {
		t.Fatal(reg, err)
	}
	bin := t.TempDir()
	started := filepath.Join(bin, "started")
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("TEST_STARTED", started)
	if err := os.WriteFile(filepath.Join(bin, "podman"), []byte(`#!/bin/sh
: > "$TEST_STARTED"
exec sleep 15
`), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- RemoveReview(ctx, state.root, f.git, true, &out) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, err = os.Stat(started)
		if !os.IsNotExist(err) || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if result := <-done; err != nil || !errors.Is(result, context.Canceled) || strings.Contains(out.String(), "Warning:") {
		t.Fatal(err, result, out.String())
	}
	receipt, err := state.ReadReviewReceipt()
	if err != nil || receipt == nil || receipt.Remote() != reg.Remote || f.run(f.project, "remote") != reg.Remote.Name {
		t.Fatal(receipt, err)
	}
}

func TestLaunchRegistrationRollback(t *testing.T) {
	for _, initial := range []string{"neither", "remote", "receipt", "both", "old-worktree"} {
		t.Run(initial, func(t *testing.T) {
			f := newCloneFixture(t)
			isolatedRegistrationConfig(t, f.root)
			emptyPodman(t)
			state := testStateLayout(t, f.root)
			ctx := t.Context()
			remote := ReviewRemote{"jailbox", "jailbox::" + relayTestProjectID}
			if initial == "remote" || initial == "both" {
				f.run(f.project, "remote", "add", remote.Name, remote.Address)
			}
			if initial == "receipt" || initial == "both" {
				if err := state.recordReviewReceipt(f.project, remote); err != nil {
					t.Fatal(err)
				}
			}
			if initial == "old-worktree" {
				old := ReviewRemote{"jailbox-old", remote.Address}
				f.run(f.project, "remote", "add", old.Name, old.Address)
				f.run(f.project, "update-ref", "refs/remotes/jailbox-old/main", "HEAD")
				if err := state.recordReviewReceipt(f.project, old); err != nil {
					t.Fatal(err)
				}
			}
			f.run(f.project, "update-ref", "refs/remotes/jailbox/keep", "HEAD")
			before := checkoutFiles(t, f.project)
			receipt, err := state.ReadReviewReceipt()
			if err != nil {
				t.Fatal(err)
			}
			reg, err := state.registerReview(ctx, f.git, f.project, relayTestProjectID, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			if err := reg.Rollback(ctx, state.root, f.git, f.project, io.Discard); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, checkoutFiles(t, f.project)) {
				t.Error("rollback changed host config or refs")
			}
			if got, err := state.ReadReviewReceipt(); err != nil || !reflect.DeepEqual(got, receipt) {
				t.Errorf("receipt changed: %+v %v", got, err)
			}
		})
	}
}

func TestRollbackAfterRemoteAddFailure(t *testing.T) {
	for _, timing := range []string{"before", "after"} {
		t.Run(timing, func(t *testing.T) {
			f := newCloneFixture(t)
			isolatedRegistrationConfig(t, f.root)
			emptyPodman(t)
			state := testStateLayout(t, f.root)
			before := checkoutFiles(t, f.project)
			t.Setenv("TEST_GIT", f.git)
			t.Setenv("TEST_FAILURE", timing)
			wrapper := filepath.Join(f.root, "fail-add")
			if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
if [ "$1 $2" = "remote add" ]; then
    if [ "$TEST_FAILURE" = after ]; then "$TEST_GIT" "$@" || exit 2; fi
    exit 1
fi
exec "$TEST_GIT" "$@"
`), 0700); err != nil {
				t.Fatal(err)
			}
			reg, err := state.registerReview(t.Context(), wrapper, f.project, relayTestProjectID, io.Discard)
			if err == nil || (f.run(f.project, "remote") == "jailbox") != (timing == "after") {
				t.Fatalf("wrong failure: %v", err)
			}
			if err := reg.Rollback(t.Context(), state.root, f.git, f.project, io.Discard); err != nil {
				t.Fatal(err)
			}
			if receipt, err := state.ReadReviewReceipt(); err != nil || receipt != nil || !reflect.DeepEqual(before, checkoutFiles(t, f.project)) {
				t.Fatalf("incomplete rollback: %+v %v", receipt, err)
			}
		})
	}
}

func TestRegistrationRollbackRetry(t *testing.T) {
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	emptyPodman(t)
	state := testStateLayout(t, f.root)
	reg, err := state.registerReview(t.Context(), f.git, f.project, relayTestProjectID, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	rollback := func() error { return reg.Rollback(t.Context(), state.root, f.git, f.project, io.Discard) }
	blocked := func() {
		t.Helper()
		before := checkoutFiles(t, f.project)
		if err := rollback(); err == nil {
			t.Fatal("unsafe rollback reported success")
		}
		if receipt, err := state.ReadReviewReceipt(); err != nil || receipt == nil || receipt.Remote() != reg.Remote || !reflect.DeepEqual(before, checkoutFiles(t, f.project)) {
			t.Fatalf("lost registration: %+v %v", receipt, err)
		}
	}
	f.run(f.project, "config", "remote.jailbox.prune", "true")
	blocked()
	f.run(f.project, "config", "--unset", "remote.jailbox.prune")
	f.run(f.project, "remote", "set-url", "jailbox", "changed")
	blocked()
	f.run(f.project, "remote", "set-url", "jailbox", reg.Remote.Address)
	f.write(f.project, ".git/config.lock", "locked")
	blocked()
	if err := os.Remove(filepath.Join(f.project, ".git/config.lock")); err != nil {
		t.Fatal(err)
	}
	if err := rollback(); err != nil {
		t.Fatal(err)
	}
	if receipt, err := state.ReadReviewReceipt(); err != nil || receipt != nil || f.run(f.project, "remote") != "" {
		t.Fatal("retry left registration")
	}
}

type failedConfirmation string

func (answer failedConfirmation) Read(p []byte) (int, error) {
	return copy(p, answer), io.ErrUnexpectedEOF
}

type failedListing string

func (at failedListing) Write(p []byte) (int, error) {
	if i := bytes.Index(p, []byte(at)); i >= 0 {
		return i + 1, io.ErrClosedPipe
	}
	return len(p), nil
}

func TestUninstallNeedsCompleteConsent(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	emptyPodman(t)
	receipt, err := r.state.ReadReviewReceipt()
	if err != nil || receipt == nil {
		t.Fatal(receipt, err)
	}
	r.run(r.project, "update-ref", "refs/remotes/"+string(receipt.Name)+"/work", r.base)
	before := r.run(r.project, "for-each-ref")
	config := r.run(r.project, "config", "--local", "--list")
	for _, tc := range []struct {
		name    string
		in      io.Reader
		out     io.Writer
		failure error
	}{
		{"listing", strings.NewReader("yes\n"), failedListing(" in "), io.ErrClosedPipe},
		{"prompt", strings.NewReader("yes\n"), failedListing("Remove them?"), io.ErrClosedPipe},
		{"truncated", strings.NewReader("y"), io.Discard, io.EOF},
		{"partial error", failedConfirmation("y"), io.Discard, io.ErrUnexpectedEOF},
		{"complete with error", failedConfirmation("yes\n"), io.Discard, io.ErrUnexpectedEOF},
		{"decline", strings.NewReader("n\n"), io.Discard, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := UninstallReviews(t.Context(), r.stateHome, r.git, tc.in, tc.out); !errors.Is(err, tc.failure) {
				t.Fatal(err)
			}
			current, err := r.state.ReadReviewReceipt()
			if err != nil || !reflect.DeepEqual(current, receipt) || before != r.run(r.project, "for-each-ref") || config != r.run(r.project, "config", "--local", "--list") {
				t.Fatal("unconfirmed removal changed state", err)
			}
		})
	}
}

package gitrelay

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"testing"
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
	if err := RemoveReview(ctx, state.root, f.git, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	exists, _, err := remoteInventory(ctx, f.git, f.project, remote.Name)
	if err != nil || exists {
		t.Fatalf("interrupted registration survived cleanup: %t, %v", exists, err)
	}
}

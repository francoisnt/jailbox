package forwarding

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
)

func internalManifest(project string) manifest {
	return manifest{
		Project: []byte(project), RelayGit: []byte("/usr/bin/git"),
		ProbeKey: randomKey(),
	}
}

func writeRecoveryManifest(t *testing.T, state string, saved manifest) {
	t.Helper()
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, manifestFile), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryRequiresRecordedState(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "forwarding")
	t.Chdir(root)
	if err := recoveryPlan(state, "/usr/bin/git", "/project"); err == nil {
		t.Fatal("missing state authorized recovery")
	}
	writeRecoveryManifest(t, state, internalManifest("/project"))
	if err := os.Chmod(state, 0000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(state, 0700)
	if err := recoveryPlan(state, "/usr/bin/git", "/project"); err == nil {
		t.Fatal("unreadable state authorized recovery")
	}
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := recoveryPlan(state, "/usr/bin/git", "/project"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][2]string{{"/other/git", "/project"}, {"/usr/bin/git", "/other"}} {
		if err := recoveryPlan(state, args[0], args[1]); err == nil {
			t.Fatal("changed relay accepted")
		}
	}
	saved := internalManifest("/project")
	saved.ProbeKey = nil
	if saved.compatible("/project", "/usr/bin/git") == nil {
		t.Fatal("missing probe key accepted")
	}
}

func TestRetiredServiceCannotAdmitRelay(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "forwarding")
	relay := filepath.Join(root, "git-relay")
	if err := os.Mkdir(relay, 0700); err != nil {
		t.Fatal(err)
	}
	old := internalManifest("/project")
	writeRecoveryManifest(t, state, old)
	t.Chdir(state)
	ctx := context.Background()
	admission, err := admitRelay(ctx, relay, old)
	if err != nil {
		t.Fatal(err)
	}
	admission.Close()
	if err := retire(state); err != nil {
		t.Fatal(err)
	}
	if err := gitrelay.Quiesce(ctx, relay, io.Discard); err != nil {
		t.Fatal(err)
	}
	if admission, err := admitRelay(ctx, relay, old); err == nil {
		admission.Close()
		t.Fatal("retired service admitted a transfer")
	}
	// Even reusing the same state path and container identity does not make
	// an old saved service eligible for admission.
	fresh := internalManifest("/project")
	writeRecoveryManifest(t, state, fresh)
	t.Chdir(state)
	if admission, err := admitRelay(ctx, relay, old); err == nil {
		admission.Close()
		t.Fatal("replacement service authorized an old worker")
	}
	admission, err = admitRelay(ctx, relay, fresh)
	if err != nil {
		t.Fatal(err)
	}
	admission.Close()
}

func TestRecoveryDrainWaitsForAdmission(t *testing.T) {
	root := t.TempDir()
	relay := filepath.Join(root, "git-relay")
	if err := os.Mkdir(relay, 0700); err != nil {
		t.Fatal(err)
	}
	admission, err := gitrelay.BeginTransfer(context.Background(), relay)
	if err != nil {
		t.Fatal(err)
	}
	defer admission.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := gitrelay.Quiesce(ctx, relay, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain did not wait for admitted transfer: %v", err)
	}
	admission.Close()
	if err := gitrelay.Quiesce(context.Background(), relay, io.Discard); err != nil {
		t.Fatal(err)
	}
}

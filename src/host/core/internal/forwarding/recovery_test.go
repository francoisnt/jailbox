package forwarding

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/host/core/internal/gitrelay"
	"golang.org/x/sys/unix"
)

func internalManifest(project string) manifest {
	return manifest{
		Project: []byte(project), RelayGit: []byte("/usr/bin/git"),
		ActiveRequests: []string{"P", "R"}, Hash: hash(nil), ProbeKey: randomKey(),
	}
}

func TestRecoveryDeclarations(t *testing.T) {
	saved := internalManifest("/project")
	for _, tc := range []struct {
		name       string
		recorded   []string
		hostPolicy bool
		git        string
		policy     []byte
		allow      bool
	}{
		{"internal", []string{"P", "R"}, false, "/usr/bin/git", nil, true},
		{"old host commands", []string{"D", "P", "R"}, false, "/usr/bin/git", nil, false},
		{"current host commands", []string{"P", "R"}, true, "/usr/bin/git", nil, false},
		{"missing declaration", nil, false, "/usr/bin/git", nil, false},
		{"unknown recorded type", []string{"P", "R", "Z"}, false, "/usr/bin/git", nil, false},
		{"duplicate record", []string{"P", "R", "R"}, false, "/usr/bin/git", nil, false},
		{"changed Git", []string{"P", "R"}, false, "/other/git", nil, false},
		{"inconsistent policy", []string{"P", "R"}, false, "/usr/bin/git", []byte("# policy"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := saved
			record.ActiveRequests = tc.recorded
			drains, err := recoveryDrains(record, tc.policy, tc.hostPolicy, tc.git, "/project", hash(nil))
			if (err == nil) != tc.allow {
				t.Fatalf("recovery allowed=%t, want %t, error=%v", err == nil, tc.allow, err)
			}
			if tc.allow && !slices.Equal(drains, []string{"R"}) {
				t.Fatalf("wrong drain list: %q", drains)
			}
		})
	}
	// A new dispatch entry without an explicit recovery classification must
	// fail even when it would not be activated by this launch.
	requestTypes['Z'] = requestDeclaration{handle: commandRequest, enabled: func(_, _ bool) bool { return false }}
	defer delete(requestTypes, 'Z')
	if _, err := recoveryDrains(saved, nil, false, "/usr/bin/git", "/project", hash(nil)); err == nil {
		t.Fatal("undeclared request type permitted recovery")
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
	if err := os.WriteFile(filepath.Join(state, policyFile), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRecoveryRequiresRecordedState(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "forwarding")
	t.Chdir(root)
	if _, err := recoveryPlan(state, false, "/usr/bin/git", "/project", hash(nil)); err == nil {
		t.Fatal("missing state authorized recovery")
	}
	writeRecoveryManifest(t, state, internalManifest("/project"))
	if err := os.Chmod(state, 0000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(state, 0700)
	if _, err := recoveryPlan(state, false, "/usr/bin/git", "/project", hash(nil)); err == nil {
		t.Fatal("unreadable state authorized recovery")
	}
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	if plan, err := recoveryPlan(state, false, "/usr/bin/git", "/project", hash(nil)); err != nil || plan != "R" {
		t.Fatalf("valid recovery plan: %q, %v", plan, err)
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
	if err := drainRequest(ctx, root, "R", io.Discard); err != nil {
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
	if err := drainRequest(ctx, root, "R", io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("drain did not wait for admitted transfer: %v", err)
	}
	admission.Close()
	if err := drainRequest(context.Background(), root, "R", io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestRepublishRetainsExistingShims(t *testing.T) {
	t.Chdir(t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	server := filepath.Join(root, "server")
	shims := filepath.Join(server, "host-commands")
	state := filepath.Join(root, "forwarding")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(shims, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shims, 0755); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(shims)
	if err != nil {
		t.Fatal(err)
	}
	saved := internalManifest(project)
	fd, err := unix.Open(project, dirFlags, 0)
	if err != nil {
		t.Fatal(err)
	}
	saved.Identity, err = directoryID(fd)
	unix.Close(fd)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := publish(project, state, server, saved.Hash, nil, nil, data, true); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(shims)
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("resume replaced its existing shim directory")
	}
	if err := inspectState(state); err != nil {
		t.Fatal(err)
	}
	manifest, err := loadManifest()
	if err != nil || !slices.Equal(manifest.ProbeKey, saved.ProbeKey) {
		t.Fatal("resume did not publish the replacement service")
	}
	if err := retire(state); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shims, "unexpected"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := publish(project, state, server, saved.Hash, nil, nil, data, true); err == nil {
		t.Fatal("resume accepted a nonempty shim directory")
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("failed resume published forwarding state")
	}
}

package forwarding

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTunnelRetriesOriginalContainer(t *testing.T) {
	dir := t.TempDir()
	generation := strings.Repeat("a", 64)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("TUNNEL_FIXTURE", dir)
	t.Setenv("TUNNEL_ID", generation)
	writeFixture(t, filepath.Join(dir, "podman"), `#!/bin/sh
[ "$#" = 3 ] && [ "$1" = container ] && [ "$3" = "$TUNNEL_ID" ] || exit 126
case "$2" in
    exists) exit 125 ;;
    inspect)
        printf '%s\n' "$3" >> "$TUNNEL_FIXTURE/inspections"
        state=$(cat "$TUNNEL_FIXTURE/state")
        case "$state" in
            running) printf '[{"Id":"%s","State":{"Status":"running","Running":true}}]\n' "$3" ;;
            exited) printf '[{"Id":"%s","State":{"Status":"exited","Running":false}}]\n' "$3" ;;
            *) exit 125 ;;
        esac
        ;;
esac
`, 0755)
	ssh := filepath.Join(dir, "ssh")
	writeFixture(t, ssh, "#!/bin/sh\nprintf 'ready\\n'\nexec /bin/cat >/dev/null\n", 0755)
	state := filepath.Join(dir, "state")
	writeFixture(t, state, "failed", 0600)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	ready := make(chan *child)
	done := make(chan error, 1)
	go func() {
		done <- maintainTunnel(ctx, manifest{SSH: []byte(ssh)}, generation, "/unused", "test", ready, nil)
	}()
	tunnel := func() *child {
		t.Helper()
		select {
		case c := <-ready:
			return c
		case err := <-done:
			t.Fatalf("service exited before establishing the tunnel: %v", err)
		case <-ctx.Done():
			t.Fatal("timed out waiting for the tunnel")
		}
		return nil
	}

	first := tunnel()
	if err := first.process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		data, _ := os.ReadFile(filepath.Join(dir, "inspections"))
		return strings.Count(string(data), generation) >= 2
	})
	writeFixture(t, state, "running", 0600)
	second := tunnel()
	if second.process.Pid == first.process.Pid {
		t.Fatal("lost SSH process was reused")
	}
	writeFixture(t, state, "exited", 0600)
	if err := second.process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil || ctx.Err() != nil {
			t.Fatalf("tunnel retirement: %v, %v", err, ctx.Err())
		}
	case <-ctx.Done():
		t.Fatal("confirmed exit did not retire the tunnel")
	}
}

func TestRetireStalledTunnel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TUNNEL_FIXTURE", dir)
	ssh := filepath.Join(dir, "ssh")
	writeFixture(t, ssh, "#!/bin/sh\ntouch \"$TUNNEL_FIXTURE/started\"\nexec sleep 60\n", 0755)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := runTunnel(ctx, manifest{SSH: []byte(ssh)}, "/unused", "test", make(chan *child), nil)
		done <- err
	}()
	waitFor(t, func() bool {
		_, err := os.Stat(filepath.Join(dir, "started"))
		return err == nil
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retirement waited for the connection attempt")
	}
}

func TestFailedTunnelDiagnostics(t *testing.T) {
	ssh := filepath.Join(t.TempDir(), "ssh")
	writeFixture(t, ssh, "#!/bin/sh\nprintf 'fixture SSH failure\\n' >&2\nexit 255\n", 0755)
	var logged bytes.Buffer
	if _, err := runTunnel(t.Context(), manifest{SSH: []byte(ssh)}, "/unused", "test", make(chan *child), &logged); err != nil {
		t.Fatal(err)
	}
	if strings.Count(logged.String(), "fixture SSH failure") != 1 {
		t.Fatalf("SSH attempt diagnostics: %q", logged.String())
	}
}

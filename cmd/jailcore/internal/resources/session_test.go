package resources

import (
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	batch "github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/internal/readiness"
)

func TestSessionTransport(t *testing.T) {
	const remote = "/project with spaces"
	response, status, calls := "ok\n", 0, 0
	var paths []string
	o := New(nil, func(cmd *exec.Cmd) error {
		calls++
		var requests []readiness.Check
		if err := json.NewDecoder(cmd.Stdin).Decode(&requests); err != nil || len(requests) != 1 || requests[0].Kind != "session" {
			t.Fatal("incorrect session payload", err)
		}
		paths = nil
		for _, v := range requests[0].Args {
			paths = append(paths, string(v))
		}
		if err := readiness.WriteRecord(cmd.Stdout, readiness.Result{Kind: "session", Output: []byte(response)}); err != nil {
			t.Fatal(err)
		}
		if status != 0 {
			return exec.Command("sh", "-c", fmt.Sprintf("exit %d", status)).Run()
		}
		return nil
	}, io.Discard)
	query := func(mode, want string) {
		t.Helper()
		err := o.Session(t.Context(), batch.Target{Config: "config", Host: "box", Release: "dev"}, Session{
			Mode: mode, Remote: remote,
		})
		if want == "ok" && err == nil {
			return
		}
		if _, local := err.(LocalProblem); local && want == "local" {
			return
		}
		if refusal, ok := err.(compatibility.Refusal); ok && (want == "refuse" || strings.Contains(refusal.Error(), want)) {
			return
		}
		t.Fatalf("response %q status %d: %T %v, want %q", response, status, err, err, want)
	}
	query("full", "ok")
	if calls != 1 || !slices.Equal(paths, []string{remote, ""}) {
		t.Fatal(calls, paths)
	}
	for _, token := range strings.Fields("identity authorized-keys project-write sockets hardening proxy-env direct-route root-mount portal-mount garbage") {
		response = token + "\n"
		want := "refuse"
		if token == "project-write" {
			want = "local"
		} else if token == "root-mount" {
			want = "read-only mount '/'"
		}
		query("full", want)
	}
	for _, response = range []string{"", "ok", "ok\n\n", "noise\nok\n"} {
		query("full", "check shell startup files for unexpected output")
	}
	response = "ok\n"
	for _, status = range []int{1, 255} {
		query("full", fmt.Sprintf("SSH validation command failed (exit %d; transport or remote execution error)", status))
	}
}

func TestSidecarCommand(t *testing.T) {
	for _, transport := range []error{nil, io.ErrUnexpectedEOF} {
		o := New(nil, func(cmd *exec.Cmd) error {
			if cmd.Stdin != nil || !slices.Equal(cmd.Args, []string{"podman", "exec", "fixture-proxy", "/usr/local/lib/jailbox/jailbox-container", "1.2.3", "proxy-ready", "10.89.0.1", "10.0.0.2", "jailbox-egress-denied-0.invalid"}) {
				t.Fatal(cmd.Args)
			}
			fmt.Fprint(cmd.Stdout, "route-ok\ndenied\n")
			return transport
		}, io.Discard)
		err := o.ProxyReady(t.Context(), "1.2.3", ProxyProbe{Gateway: "10.89.0.1", Name: "fixture-proxy", URL: "http://10.0.0.2:8888", Hosts: []string{"example.com"}})
		if (err == nil) != (transport == nil) {
			t.Fatal(err)
		}
	}
}

func TestAttachmentChecksAreReadOnly(t *testing.T) {
	o := New(nil, func(cmd *exec.Cmd) error {
		var checks []readiness.Check
		if err := json.NewDecoder(cmd.Stdin).Decode(&checks); err != nil {
			t.Fatal(err)
		}
		if len(checks) != 1 || checks[0].Kind != "session" || len(checks[0].Args) != 2 || string(checks[0].Args[0]) != "/project" {
			t.Fatal(checks)
		}
		return readiness.WriteRecord(cmd.Stdout, readiness.Result{Kind: "session", Output: []byte("ok\n")})
	}, io.Discard)
	err := o.Session(t.Context(), batch.Target{Release: "dev"}, Session{Mode: "full", Remote: "/project"})
	if err != nil {
		t.Fatal(err)
	}
}

func TestWildcardUpstream(t *testing.T) {
	o := New(nil, func(cmd *exec.Cmd) error {
		var checks []readiness.Check
		if err := json.NewDecoder(cmd.Stdin).Decode(&checks); err != nil {
			t.Fatal(err)
		}
		if len(checks) != 2 || checks[1].Kind != "upstream" || string(checks[1].Args[1]) != "example.com" {
			t.Fatal(checks)
		}
		for _, result := range []readiness.Result{{Kind: "denial", Output: []byte("403")}, {Kind: "upstream"}} {
			if err := readiness.WriteRecord(cmd.Stdout, result); err != nil {
				return err
			}
		}
		return nil
	}, io.Discard)
	if err := o.Egress(t.Context(), batch.Target{Release: "dev"}, Egress{Launch: true, State: "running", URL: "http://10.0.0.2:8888", Allowed: []string{"*.example.com"}}); err != nil {
		t.Fatal(err)
	}
}

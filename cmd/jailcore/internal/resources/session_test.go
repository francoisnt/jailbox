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
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/readiness"
)

func TestSessionTransport(t *testing.T) {
	const remote = "/project with spaces"
	dir := t.TempDir()
	writeFixture(t, dir+"/setup", "script", 0700)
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
	query := func(mode, want string, ro ...string) {
		t.Helper()
		err := o.Session(t.Context(), batch.Target{Config: "config", Host: "box", Release: "dev"}, Session{
			Mode: mode, Remote: remote, Writable: true, Project: dir, ReadOnly: ro,
			Setup: hostinputs.SetupScripts{Recipient: "setup", Provider: "input"},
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
	pathsToCheck := []string{"policy with spaces", "literal\\path\nnext"}
	query("full", "ok", pathsToCheck...)
	if calls != 1 || !slices.Equal(paths, []string{"full", remote, "", "true", "0", "0", "3", "/", remote + "/" + pathsToCheck[0], remote + "/" + pathsToCheck[1]}) {
		t.Fatal(calls, paths)
	}
	for _, token := range strings.Fields("identity authorized-keys project-write sockets hardening proxy-env direct-route mount:0 mount:1 mount:2 mount:999999999999999999999999 garbage") {
		response = token + "\n"
		want := "refuse"
		if token == "project-write" {
			want = "local"
		}
		query("full", want, pathsToCheck...)
	}
	for _, response = range []string{"", "ok", "ok\n\n", "noise\nok\n"} {
		query("full", "check shell startup files for unexpected output")
	}
	response = "ok\n"
	for _, status = range []int{1, 255} {
		query("full", fmt.Sprintf("SSH validation command failed (exit %d; transport or remote execution error)", status))
	}
	status = 0
	query("mounts", "ok")
	if !slices.Equal(paths, []string{"mounts", remote, "", "true", "0", "0", "1", "/"}) {
		t.Fatal(paths)
	}
	for mode, count := range map[string]string{"full": "2", "launch": "3"} {
		query(mode, "ok", "setup", "input")
		if !slices.Equal(paths, []string{mode, remote, "", "true", "0", "0", count, "/", remote + "/setup", remote + "/input"}) {
			t.Fatal(paths)
		}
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
		if len(checks) != 2 || checks[0].Kind != "session" || string(checks[0].Args[0]) != "full" || checks[1].Kind != "downloader" || string(checks[1].Args[0]) != "check-disable" {
			t.Fatal(checks)
		}
		if err := readiness.WriteRecord(cmd.Stdout, readiness.Result{Kind: "session", Output: []byte("ok\n")}); err != nil {
			return err
		}
		return readiness.WriteRecord(cmd.Stdout, readiness.Result{Kind: "downloader", Exit: 1})
	}, io.Discard)
	err := o.Session(t.Context(), batch.Target{Release: "dev"}, Session{Mode: "full", Remote: "/project", Write: []string{"lane"}, CheckDisabled: true})
	if _, ok := err.(StaleDownloader); !ok {
		t.Fatal(err)
	}
}

func TestWildcardUpstream(t *testing.T) {
	o := New(nil, func(cmd *exec.Cmd) error {
		var checks []readiness.Check
		if err := json.NewDecoder(cmd.Stdin).Decode(&checks); err != nil {
			t.Fatal(err)
		}
		if len(checks) != 3 || checks[2].Kind != "upstream" || string(checks[2].Args[1]) != "example.com" {
			t.Fatal(checks)
		}
		for _, result := range []readiness.Result{{Kind: "downloader"}, {Kind: "denial", Output: []byte("403")}, {Kind: "upstream"}} {
			if err := readiness.WriteRecord(cmd.Stdout, result); err != nil {
				return err
			}
		}
		return nil
	}, io.Discard)
	if err := o.Egress(t.Context(), batch.Target{Release: "dev"}, Egress{Phase: "launch", State: "running", URL: "http://10.0.0.2:8888", Allowed: []string{"*.example.com"}}); err != nil {
		t.Fatal(err)
	}
}

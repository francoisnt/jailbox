package resources

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/readiness"
)

const checks = "../../../../container/checks"

func TestSessionTransport(t *testing.T) {
	payload := checks + "/validate-session.sh"
	contents, err := os.ReadFile(payload)
	if err != nil {
		t.Fatal(err)
	}
	const remote = "/project with spaces"
	dir := t.TempDir()
	writeFixture(t, dir+"/setup", "script", 0700)
	response, status, calls := "ok\n", 0, 0
	var paths []string
	o := New(nil, func(cmd *exec.Cmd) error {
		calls++
		var requests []readiness.Check
		if err := json.NewDecoder(cmd.Stdin).Decode(&requests); err != nil || len(requests) != 1 || requests[0].Kind != "session" || !bytes.Equal(requests[0].Input, contents) {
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
	query := func(file, mode, want string, ro ...string) {
		t.Helper()
		args := []string{"config", "box", file, mode, remote, "", "true", "", dir, "setup", "input", "0", "0", fmt.Sprint(len(ro))}
		got, err := o.Query(t.Context(), "dev", "session", append(args, ro...)...)
		if err != nil || !strings.Contains(got, want) {
			t.Fatalf("response %q status %d: %q %v, want %q", response, status, got, err, want)
		}
	}
	pathsToCheck := []string{"policy with spaces", "literal\\path\nnext"}
	query(payload, "full", "ok", pathsToCheck...)
	if calls != 1 || !slices.Equal(paths, []string{"full", remote, "", "true", "0", "0", "3", "/", remote + "/" + pathsToCheck[0], remote + "/" + pathsToCheck[1]}) {
		t.Fatal(calls, paths)
	}
	for _, token := range strings.Fields("identity authorized-keys project-write sockets hardening proxy-env direct-route mount:0 mount:1 mount:2 mount:999999999999999999999999 garbage") {
		response = token + "\n"
		want := "refuse "
		if token == "project-write" {
			want = "local "
		}
		query(payload, "full", want, pathsToCheck...)
	}
	for _, response = range []string{"", "ok", "ok\n\n", "noise\nok\n"} {
		query(payload, "full", "check shell startup files for unexpected output")
	}
	response = "ok\n"
	for _, status = range []int{1, 255} {
		query(payload, "full", fmt.Sprintf("SSH validation command failed (exit %d; transport or remote execution error)", status))
	}
	status = 0
	before := calls
	for _, file := range []string{dir + "/missing", dir} {
		query(file, "full", "could not read local validation payload")
	}
	if before != calls {
		t.Fatal("transport ran after local read failure")
	}
	query(payload, "mounts", "ok")
	if !slices.Equal(paths, []string{"mounts", remote, "", "true", "0", "0", "1", "/"}) {
		t.Fatal(paths)
	}
	for mode, count := range map[string]string{"full": "2", "launch": "3"} {
		query(payload, mode, "ok", "setup", "input")
		if !slices.Equal(paths, []string{mode, remote, "", "true", "0", "0", count, "/", remote + "/setup", remote + "/input"}) {
			t.Fatal(paths)
		}
	}
}

func TestProxyPayload(t *testing.T) {
	dir := t.TempDir()
	awk, err := exec.LookPath("awk")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_AWK", awk)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("FIXTURE", dir)
	writeFixture(t, dir+"/awk", `#!/bin/sh
exec "$REAL_AWK" -f - "$FIXTURE/routes"
`, 0700)
	writeFixture(t, dir+"/nc", `#!/bin/sh
echo probe >> "$FIXTURE/calls"
cat >/dev/null
printf 'HTTP/1.0 403 Forbidden\r\n\r\n'
`, 0700)
	for _, scenario := range []string{"healthy", "bad-route", "transport", "missing", "directory"} {
		path, gateway, want, calls := checks, "0100590A", "ok", "exec\nprobe\n"
		observed := ""
		o := New(nil, func(cmd *exec.Cmd) error {
			if !slices.Equal(cmd.Args[:8], []string{"podman", "exec", "-i", "-e", "EXPECTED_GATEWAY=10.89.0.1", "fixture-proxy", "sh", "-c"}) {
				t.Fatal(cmd.Args)
			}
			observed += "exec\n"
			if scenario == "transport" {
				return fmt.Errorf("transport failure")
			}
			local := exec.CommandContext(t.Context(), "sh", cmd.Args[7:]...)
			local.Stdin, local.Stdout, local.Stderr = cmd.Stdin, cmd.Stdout, cmd.Stderr
			local.Env = append(os.Environ(), cmd.Args[4])
			return local.Run()
		}, io.Discard)
		switch scenario {
		case "bad-route", "transport":
			if scenario == "bad-route" {
				gateway = "0200590A"
			}
			want, calls = "proxy external default route is not ready", "exec\n"
		case "missing", "directory":
			path = dir
			script, err := os.ReadFile(checks + "/proxy-readiness.sh")
			if err != nil {
				t.Fatal(err)
			}
			writeFixture(t, dir+"/proxy-readiness.sh", string(script), 0600)
			if scenario == "directory" {
				if err = os.Mkdir(dir+"/proxy-route.awk", 0700); err != nil {
					t.Fatal(err)
				}
			}
			want, calls = "repair the jailbox installation", ""
		}
		writeFixture(t, dir+"/calls", "", 0600)
		writeFixture(t, dir+"/routes", "Iface Destination Gateway\neth0 00000000 "+gateway+"\n", 0600)
		result, err := o.proxyReady(t.Context(), []string{path, "10.89.0.1", "fixture-proxy", "http://10.0.0.2:8888", "example.com"})
		data, readErr := os.ReadFile(dir + "/calls")
		if err != nil || readErr != nil || !strings.Contains(result, want) || observed+string(data) != calls {
			t.Fatal(scenario, result, err, readErr, observed, string(data))
		}
	}
}

//go:build linux

package gitrelay

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the native SSH transport against an independent loopback server.
// The fixture uses disposable keys and strict checking of the server key.
func TestAuthenticatedSSHRelayDiagnostics(t *testing.T) {
	unavailable := func(format string, args ...any) {
		t.Helper()
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatalf(format, args...)
		}
		t.Skipf(format, args...)
	}
	const sshd = "/usr/sbin/sshd"
	if _, err := os.Stat(sshd); err != nil {
		unavailable("loopback OpenSSH server is unavailable: %v", err)
	}
	username, err := user.Current()
	if err != nil {
		unavailable("cannot identify the local fixture user: %v", err)
	}
	r := newRelayFixture(t, ModeDirect, false)
	dir := filepath.Join(r.root, "sshd")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"host", "client"} {
		cmd := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, key))
		if err := cmd.Run(); err != nil {
			unavailable("could not generate disposable SSH keys: %v", err)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	clientKey, err := os.ReadFile(filepath.Join(dir, "client.pub"))
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := os.ReadFile(filepath.Join(dir, "host.pub"))
	if err != nil {
		t.Fatal(err)
	}
	authorized := filepath.Join(dir, "authorized_keys")
	known := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(authorized, clientKey, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(known, []byte(fmt.Sprintf("[127.0.0.1]:%d %s", port, hostKey)), 0600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "sshd_config")
	// This private loopback fixture runs as the test user, without PAM or a
	// root-owned session. The temporary root may be world-writable. The
	// client still checks the pinned server key strictly.
	configText := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s\nPidFile %s\nAuthorizedKeysFile %s\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nUsePAM no\nStrictModes no\n", port,
		filepath.Join(dir, "host"), filepath.Join(dir, "pid"), authorized)
	if err := os.WriteFile(config, []byte(configText), 0600); err != nil {
		t.Fatal(err)
	}
	log, err := os.Create(filepath.Join(dir, "sshd.log"))
	if err != nil {
		t.Fatal(err)
	}
	server := exec.Command(sshd, "-D", "-e", "-f", config)
	server.Stderr = log
	if err := server.Start(); err != nil {
		log.Close()
		unavailable("could not start disposable loopback sshd: %v", err)
	}
	t.Cleanup(func() { server.Process.Kill(); server.Wait(); log.Close() })
	address := fmt.Sprintf("127.0.0.1:%d", port)
	deadline := time.Now().Add(4 * time.Second)
	for {
		conn, err := net.DialTimeout("tcp", address, 100*time.Millisecond)
		if err == nil {
			conn.Close()
			break
		}
		if time.Now().After(deadline) {
			unavailable("loopback sshd cannot listen in this environment")
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Use a dedicated real agent, rather than giving host Git a private key.
	// Keep the Unix socket path short even with a long Go test directory.
	agentDir, err := os.MkdirTemp("", "jb-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(agentDir) })
	sock := filepath.Join(agentDir, "socket")
	agent := exec.Command("ssh-agent", "-D", "-a", sock)
	if err := agent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { agent.Process.Kill(); agent.Wait() })
	t.Setenv("SSH_AUTH_SOCK", sock)
	deadline = time.Now().Add(4 * time.Second)
	for {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("disposable SSH agent did not start")
		}
		time.Sleep(50 * time.Millisecond)
	}
	addKey := func() {
		t.Helper()
		if output, err := exec.Command("ssh-add", filepath.Join(dir, "client")).CombinedOutput(); err != nil {
			t.Fatalf("load disposable SSH agent key: %v: %s", err, output)
		}
	}
	addKey()
	sshArgs := []string{"-F", os.DevNull, "-o", "BatchMode=yes", "-o", "ConnectTimeout=4", "-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + known, "-o", "IdentitiesOnly=yes", "-i", filepath.Join(dir, "client.pub"), "-p", fmt.Sprint(port)}
	preflight := exec.Command("ssh", append(sshArgs, username.Username+"@127.0.0.1", "true")...)
	if output, err := preflight.CombinedOutput(); err != nil {
		details, _ := os.ReadFile(filepath.Join(dir, "sshd.log"))
		unavailable("loopback sshd does not permit this fixture account: %v: %s\n%s", err, output, details)
	}
	global := os.Getenv("RELAY_TEST_GLOBAL")
	// The test fixture uses a private temp path without spaces on Linux.
	command := "ssh"
	for _, arg := range sshArgs {
		command += " '" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	r.run(r.root, "config", "--file", global, "core.sshCommand", command)
	r.run(r.project, "remote", "set-url", "origin", fmt.Sprintf("ssh://%s@127.0.0.1:%d%s", username.Username, port, r.upstream))
	r.relaunch(ModeDirect, false, PushAllow{})
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/ssh-work")
	if output, err := exec.Command("ssh-add", "-D").CombinedOutput(); err != nil {
		t.Fatalf("empty disposable SSH agent: %v: %s", err, output)
	}
	r.expectAuthenticationUnavailable("ssh://", sock, filepath.Join(dir, "client"))
	addKey()
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/ssh-recovered")
	// The developer's directory-specific SSH setting is applied in opt-in
	// mode as well, using the same real agent.
	conditional := filepath.Join(r.root, "ssh-conditional")
	r.run(r.root, "config", "--file", global, "--unset", "core.sshCommand")
	r.run(r.root, "config", "--file", global, "includeIf.gitdir:"+r.project+"/.path", conditional)
	r.run(r.root, "config", "--file", conditional, "core.sshCommand", command)
	r.relaunch(ModeDirect, true, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/ssh-opt-in")
	hook := filepath.Join(r.upstream, "hooks", "pre-receive")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho private-fixture-detail >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := r.try(clone, "push", "origin", "HEAD:refs/heads/ssh-refused")
	r.expectRefused(output, err, "pre-receive hook declined")
	if strings.Contains(output, "private-fixture-detail") || strings.Contains(output, "ssh://") {
		t.Error("relay exposed private transport diagnostics")
	}
}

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
	const sshd = "/usr/sbin/sshd"
	if _, err := os.Stat(sshd); err != nil {
		t.Skip("loopback OpenSSH server is unavailable")
	}
	username, err := user.Current()
	if err != nil {
		t.Skip("cannot identify the local fixture user")
	}
	r := newRelayFixture(t, ModeDirect, false)
	dir := filepath.Join(r.root, "sshd")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"host", "client"} {
		cmd := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(dir, key))
		if err := cmd.Run(); err != nil {
			t.Skip("could not generate disposable SSH keys")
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
	configText := fmt.Sprintf("Port %d\nListenAddress 127.0.0.1\nHostKey %s\nPidFile %s\nAuthorizedKeysFile %s\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nUsePAM yes\nStrictModes yes\n", port,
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
		t.Skip("could not start disposable loopback sshd")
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
			t.Skip("loopback sshd cannot listen in this environment")
		}
		time.Sleep(50 * time.Millisecond)
	}
	sshArgs := []string{"-F", os.DevNull, "-o", "BatchMode=yes", "-o", "ConnectTimeout=4", "-o", "StrictHostKeyChecking=yes",
		"-o", "UserKnownHostsFile=" + known, "-o", "IdentitiesOnly=yes", "-i", filepath.Join(dir, "client"), "-p", fmt.Sprint(port)}
	preflight := exec.Command("ssh", append(sshArgs, username.Username+"@127.0.0.1", "true")...)
	if err := preflight.Run(); err != nil {
		t.Skip("loopback sshd does not permit this fixture account")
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

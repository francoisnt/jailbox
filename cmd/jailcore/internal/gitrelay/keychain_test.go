package gitrelay

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The hosted Mac is disposable. Never change a developer's keychain search
// list: the caller restricts this exercise to a hosted macOS CI runner.
func testKeychainRelay(t *testing.T, r relayFixture, global, host string) {
	t.Helper()
	security := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "/usr/bin/security", args...).CombinedOutput()
		return strings.TrimSpace(string(output)), err
	}
	run := func(args ...string) string {
		t.Helper()
		output, err := security(args...)
		if err != nil {
			t.Fatalf("temporary keychain %q: %v: %s", args[0], err, output)
		}
		return output
	}
	paths := func(output string) []string {
		t.Helper()
		var result []string
		for _, line := range strings.Split(output, "\n") {
			if line = strings.TrimSpace(line); line == "" {
				continue
			}
			path, err := strconv.Unquote(line)
			if err != nil {
				t.Fatalf("unexpected security keychain path: %q", line)
			}
			result = append(result, path)
		}
		return result
	}
	previous := paths(run("list-keychains", "-d", "user"))
	previousDefault := paths(run("default-keychain", "-d", "user"))
	keychain := filepath.Join(r.root, "relay-fixture.keychain-db")
	const password = "disposable-keychain-password"
	run("create-keychain", "-p", password, keychain)
	t.Cleanup(func() {
		// Restore the previous state even on a failed relay assertion.
		for _, args := range [][]string{
			append([]string{"default-keychain", "-d", "user", "-s"}, previousDefault...),
			append([]string{"list-keychains", "-d", "user", "-s"}, previous...),
			{"delete-keychain", keychain},
		} {
			if output, err := security(args...); err != nil {
				t.Errorf("restore temporary keychain %q: %v: %s", args[0], err, output)
			}
		}
	})
	run("list-keychains", "-d", "user", "-s", keychain)
	run("default-keychain", "-d", "user", "-s", keychain)
	run("unlock-keychain", "-p", password, keychain)
	r.run(r.root, "config", "--file", global, "credential.helper", "osxkeychain")

	credential := "protocol=https\nhost=" + host + "\nusername=fixture\npassword=disposable-password\n\n"
	helper := func(operation string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cmd := gitCommand(ctx, r.git, r.root, "", "credential-osxkeychain", operation)
		cmd.Stdin = strings.NewReader(credential)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("native Keychain helper %s: %v: %s", operation, err, output)
		}
	}
	helper("store")
	r.relaunch(ModeDirect, false, PushAllow{})
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/keychain-work")
	helper("erase")
	r.expectAuthenticationUnavailable(host, "disposable-password")
	helper("store")
	r.relaunch(ModeDirect, false, PushAllow{})
	r.sandbox(clone, "fetch", "-q", "origin")
	r.sandbox(clone, "push", "-q", "origin", "HEAD:refs/heads/keychain-recovered")
}

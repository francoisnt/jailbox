package relayconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (string, string, string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	dir := filepath.Join(project, ".git")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(dir, "config")
	text := `[core]
	repositoryformatversion = 0
	hooksPath = custom-hooks
[branch "main"]
	remote = origin
	merge = refs/heads/main
[remote "personal"]
	url = /private/personal.git
[remote "origin"]
	url = old-url
	pushurl = old-push
	fetch = old-fetch
[include]
	path = unrelated-config
`
	if err := os.WriteFile(config, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	return git, project, config
}

func TestSynchronizeLocalRemotes(t *testing.T) {
	git, project, config := fixture(t)
	read := func(key string) string {
		t.Helper()
		cmd := exec.Command(git, "config", "--file", config, "--no-includes", "--get-all", key)
		data, err := cmd.Output()
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(string(data), "\n")
	}
	if err := syncConfig(git, project, []string{"origin", "fork.team", "percent%remote"}); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"remote.origin.url":         relayURL("origin"),
		"remote.origin.fetch":       "+refs/heads/*:refs/remotes/origin/*",
		"remote.origin.pushurl":     "",
		"remote.fork.team.url":      relayURL("fork.team"),
		"remote.percent%remote.url": relayURL("percent%remote"),
		"protocol.ext.allow":        "always",
		"branch.main.remote":        "origin",
		"branch.main.merge":         "refs/heads/main",
		"core.hooksPath":            "custom-hooks",
		"remote.personal.url":       "/private/personal.git",
		"include.path":              "unrelated-config",
		managedKey:                  "origin\nfork.team\npercent%remote",
	} {
		if got := read(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	raw, err := os.ReadFile(config)
	if err != nil || !strings.Contains(string(raw), `[remote "origin"]`) || !strings.Contains(string(raw), `[remote "fork.team"]`) {
		t.Fatalf("editors must see literal remote sections: %s, %v", raw, err)
	}
	for range 2 {
		if err := syncConfig(git, project, []string{"origin", "replacement"}); err != nil {
			t.Fatal(err)
		}
	}
	for key, want := range map[string]string{
		"remote.origin.url":         relayURL("origin"),
		"remote.replacement.url":    relayURL("replacement"),
		"remote.fork.team.url":      "",
		"remote.percent%remote.url": "",
		"remote.personal.url":       "/private/personal.git",
		"branch.main.remote":        "origin",
		managedKey:                  "origin\nreplacement",
	} {
		if got := read(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if err := syncConfig(git, project, nil); err != nil {
		t.Fatal(err)
	}
	if read("remote.origin.url") != "" || read(managedKey) != "" || read("remote.personal.url") != "/private/personal.git" {
		t.Fatal("removing all host remotes must preserve unrelated remotes")
	}
}

func TestFailedSynchronizationPreservesConfig(t *testing.T) {
	git, project, config := fixture(t)
	original, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	lock := config + ".lock"
	if err := os.WriteFile(lock, []byte("another Git operation"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syncConfig(git, project, []string{"origin"}); err == nil {
		t.Fatal("synchronization replaced a locked configuration")
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != string(original) {
		t.Fatalf("failed synchronization changed config: %v", err)
	}
	if data, err := os.ReadFile(lock); err != nil || string(data) != "another Git operation" {
		t.Fatalf("synchronization changed another Git lock: %v", err)
	}
	if files, err := filepath.Glob(filepath.Join(filepath.Dir(config), ".jailbox-config-*")); err != nil || len(files) != 0 {
		t.Fatalf("staging files survived failure: %v, %v", files, err)
	}
}

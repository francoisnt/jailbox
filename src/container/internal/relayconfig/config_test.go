package relayconfig

import (
	"bytes"
	"io"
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
	if err := syncConfig(git, project, []string{"origin", "fork.team", "percent%remote"}, io.Discard); err != nil {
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
		if err := syncConfig(git, project, []string{"origin", "replacement"}, io.Discard); err != nil {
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
	if err := syncConfig(git, project, nil, io.Discard); err != nil {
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
	if err := syncConfig(git, project, []string{"origin"}, io.Discard); err == nil {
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

func TestPermissionsHookKeepsProjectHooks(t *testing.T) {
	git, project, config := fixture(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if out, err := exec.Command(git, "-c", "init.templateDir=", "init", "-q", project).CombinedOutput(); err != nil {
		t.Fatalf("initialize checkout for effective config lookup: %s %v", out, err)
	}
	t.Setenv("RELAYCONFIG_TEST_GIT", git)
	shim := filepath.Join(t.TempDir(), "git")
	if err := os.WriteFile(shim, []byte(`#!/bin/sh
if [ "$1" = --version ]; then
	printf 'git version %s\n' "$RELAYCONFIG_TEST_VERSION"
elif [ "$1" = config ] && [ "$2" = --file ] && [ "$4" = --no-includes ]; then
	exec "$RELAYCONFIG_TEST_GIT" "$@"
elif [ "$1 $2 $3 $4 $5" = 'config --includes --null --get-all hook.jailbox-path-permissions.command' ]; then
	exec "$RELAYCONFIG_TEST_GIT" "$@"
else
	exit 2
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	update := func(args ...string) {
		t.Helper()
		argv := append([]string{"config", "--file", config}, args...)
		if out, err := exec.Command(git, argv...).CombinedOutput(); err != nil {
			t.Fatalf("config %v: %s %v", args, out, err)
		}
	}
	read := func(key string) string {
		t.Helper()
		out, err := exec.Command(git, "config", "--file", config, "--get-all", key).Output()
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSuffix(string(out), "\n")
	}
	update("--add", "hook.lint.command", "project-hook")
	update("--add", "hook.lint.event", "post-commit")
	for _, version := range []string{"2.53.1", "2.54.0", "2.54.0", "2.47.3"} {
		t.Setenv("RELAYCONFIG_TEST_VERSION", version)
		var diagnostics bytes.Buffer
		if err := syncConfig(shim, project, []string{"origin"}, &diagnostics); err != nil {
			t.Fatal(err)
		}
		var wantCommand, wantEvents string
		if version == "2.54.0" {
			wantCommand = permissionsCommand()
			wantEvents = "post-checkout\npost-merge\npost-rewrite\npost-commit"
		}
		if read(permissionsHook+".command") != wantCommand || read(permissionsHook+".event") != wantEvents {
			t.Fatalf("unexpected managed hook configuration for Git %s", version)
		}
		if read("hook.lint.command") != "project-hook" ||
			read("hook.lint.event") != "post-commit" || read("core.hooksPath") != "custom-hooks" {
			t.Fatal("project Git hooks changed")
		}
		if diagnostics.Len() != 0 {
			t.Fatalf("unexpected warning: %s", &diagnostics)
		}
	}

	t.Setenv("RELAYCONFIG_TEST_VERSION", "2.54.0")
	for _, commands := range [][]string{nil, {"project-hook"}, {permissionsCommand(), "project-hook"}} {
		update("--add", permissionsHook+".event", "post-merge")
		for _, command := range commands {
			update("--add", permissionsHook+".command", command)
		}
		var diagnostics bytes.Buffer
		if err := syncConfig(shim, project, []string{"origin"}, &diagnostics); err != nil {
			t.Fatal(err)
		}
		if read(permissionsHook+".command") != strings.Join(commands, "\n") ||
			read(permissionsHook+".event") != "post-merge" || read(permissionsHook+"-2.command") != "" {
			t.Fatal("changed a project hook using the reserved name")
		}
		if !strings.Contains(diagnostics.String(), "advisory Git hooks were skipped") {
			t.Fatalf("missing collision warning: %s", &diagnostics)
		}
		update("--remove-section", permissionsHook)
	}
	update("--add", permissionsCommandKey, permissionsCommand())
	update("--add", permissionsHook+".event", "post-commit")
	include := filepath.Join(filepath.Dir(config), "unrelated-config")
	included := []byte("[hook \"jailbox-path-permissions\"]\n\tcommand = project-include-hook\n\tevent = post-merge\n")
	if err := os.WriteFile(include, included, 0600); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	if err := syncConfig(shim, project, []string{"origin"}, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if read(permissionsCommandKey) != "" || read(permissionsHook+".event") != "" ||
		!strings.Contains(diagnostics.String(), "advisory Git hooks were skipped") {
		t.Fatalf("did not remove the managed override and warn about the included hook: %s", &diagnostics)
	}
	if contents, err := os.ReadFile(include); err != nil || !bytes.Equal(contents, included) ||
		read("include.path") != "unrelated-config" {
		t.Fatalf("changed the project hook included in the reserved section: %s %v", contents, err)
	}

	update("--unset-all", "include.path")
	update("--add", "includeIf.hasconfig:remote.*.url:"+relayURL("future")+".path", "unrelated-config")
	diagnostics.Reset()
	if err := syncConfig(shim, project, []string{"future"}, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if read(permissionsCommandKey) != "" || read("remote.future.url") != relayURL("future") ||
		!strings.Contains(diagnostics.String(), "advisory Git hooks were skipped") {
		t.Fatalf("installed a hook despite the include activated by the new relay URL: %s", &diagnostics)
	}
}

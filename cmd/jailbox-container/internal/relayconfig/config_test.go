package relayconfig

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

func fixture(t *testing.T) (string, string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(os.Getenv("HOME"), ".gitconfig"))
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(project, ".git")
	if output, err := exec.Command(git, "-C", project, "init", "--quiet", "--template=").CombinedOutput(); err != nil {
		t.Fatalf("initialize sandbox Git: %v: %s", err, output)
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

func TestCheckRemoteCollisionPreservesConfig(t *testing.T) {
	git, project, config := fixture(t)
	sandboxGit(t, git, project, "remote", "add", "jailbox-check", "private.git")
	assertCheckRemoteCollisionPreservesConfig(t, git, project, config)
}

func TestMalformedGlobalConfigDoesNotBlockLocalManagement(t *testing.T) {
	git, project, config := fixture(t)
	global := filepath.Join(os.Getenv("HOME"), ".gitconfig")
	const broken = "[private-destination\n"
	writeGitFixture(t, global, broken)
	if err := syncConfig(git, project, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	if _, err := observe(t.Context(), project, []string{"origin"}, &diagnostics); err == nil || strings.Contains(diagnostics.String(), "private-destination") {
		t.Fatalf("expected a failed session check without private settings: %v, %q", err, diagnostics.String())
	}
	if data, err := os.ReadFile(global); err != nil || string(data) != broken {
		t.Fatal("changed the developer's Git configuration", err)
	}
	t.Run("managed endpoint", func(t *testing.T) {
		t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
		assertCheckRemotePushURL(t, git, project, relayURL(forwardproto.CheckRemote))
	})
	writeGitFixture(t, config, "[remote \"jailbox-check\"]\n\turl = personal\n")
	assertCheckRemoteCollisionPreservesConfig(t, git, project, config)
}

func TestLocalAndIncludedCheckRemoteChanges(t *testing.T) {
	for _, scenario := range []struct {
		name               string
		collision, warning bool
		edit               func(t *testing.T, git, project, config string)
	}{
		{"removed and recreated", true, false, func(t *testing.T, git, project, config string) {
			sandboxGit(t, git, project, "remote", "remove", "jailbox-check")
			sandboxGit(t, git, project, "remote", "add", "jailbox-check", "private.git")
		}},
		{"unexpected local key", true, false, func(t *testing.T, git, project, config string) {
			sandboxGit(t, git, project, "config", "--add", "remote.jailbox-check.push", "HEAD:refs/heads/main")
		}},
		{"relative include adds push URL", false, true, func(t *testing.T, git, project, config string) {
			writeGitFixture(t, filepath.Join(filepath.Dir(config), "unrelated-config"),
				"[remote \"jailbox-check\"]\n\tpushurl = "+relayURL("origin")+"\n")
		}},
		{"outgoing URL activates an include", false, false, func(t *testing.T, git, project, config string) {
			sandboxGit(t, git, project, "config", "remote.origin.url", "old-origin")
			sandboxGit(t, git, project, "config", "--add",
				"includeIf.hasconfig:remote.*.url:old-origin.path", "old-origin-config")
			writeGitFixture(t, filepath.Join(filepath.Dir(config), "old-origin-config"),
				"[remote \"jailbox-check\"]\n\tpushurl = "+relayURL("origin")+"\n")
		}},
		{"worktree include adds push URL", false, true, func(t *testing.T, git, project, config string) {
			sandboxGit(t, git, project, "config", "--local", "extensions.worktreeConfig", "true")
			sandboxGit(t, git, project, "config", "--worktree", "include.path", "worktree-config")
			writeGitFixture(t, filepath.Join(filepath.Dir(config), "worktree-config"),
				"[remote \"jailbox-check\"]\n\tpushurl = "+relayURL("origin")+"\n")
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			git, project, config := fixture(t)
			if err := syncConfig(git, project, []string{"origin"}); err != nil {
				t.Fatal(err)
			}
			scenario.edit(t, git, project, config)
			if scenario.collision {
				assertCheckRemoteCollisionPreservesConfig(t, git, project, config)
			} else {
				if err := syncConfig(git, project, []string{"origin"}); err != nil {
					t.Fatal(err)
				}
				assertWarning(t, project, scenario.warning)
			}
		})
	}
}

func TestCheckRemoteWarnsOnPushURLActivatedByPublication(t *testing.T) {
	git, project, config := fixture(t)
	if err := syncConfig(git, project, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	sandboxGit(t, git, project, "config", "--add",
		"includeIf.hasconfig:remote.*.url:"+relayURL("future")+".path", "future-config")
	included := filepath.Join(filepath.Dir(config), "future-config")
	writeGitFixture(t, included, "[remote \"jailbox-check\"]\n\tpushurl = "+relayURL("origin")+"\n")
	assertCheckRemotePushURL(t, git, project, relayURL("jailbox-check"))

	names := []string{"origin", "future"}
	if err := syncConfig(git, project, names); err != nil {
		t.Fatalf("push URL from a newly active include returned %v", err)
	}
	// The new relay URL is installed and Git applies the conditional include.
	assertCheckRemotePushURL(t, git, project, relayURL("origin"))
	assertWarning(t, project, true)
	if err := os.Remove(included); err != nil {
		t.Fatal(err)
	}
	if err := syncConfig(git, project, names); err != nil {
		t.Fatalf("retry after removing push URL: %v", err)
	}
	assertCheckRemotePushURL(t, git, project, relayURL("jailbox-check"))
}

func TestCheckRemoteWarnsOnEffectivePushURLRewrite(t *testing.T) {
	for _, rewrite := range []string{"insteadOf", "pushInsteadOf"} {
		t.Run(rewrite, func(t *testing.T) {
			git, project, _ := fixture(t)
			writeGitFixture(t, filepath.Join(os.Getenv("HOME"), ".gitconfig"), "[include]\n\tpath = included\n")
			included := filepath.Join(os.Getenv("HOME"), "included")
			writeGitFixture(t, included,
				"[url \""+relayURL("origin")+"\"]\n\t"+rewrite+" = "+relayURL("jailbox-check")+"\n")
			names := []string{"origin"}
			if err := syncConfig(git, project, names); err != nil {
				t.Fatalf("rewrite returned %v", err)
			}
			assertCheckRemotePushURL(t, git, project, relayURL("origin"))
			assertWarning(t, project, true)
			if err := os.Remove(included); err != nil {
				t.Fatal(err)
			}
			if err := syncConfig(git, project, names); err != nil {
				t.Fatalf("retry after removing rewrite: %v", err)
			}
			assertCheckRemotePushURL(t, git, project, relayURL("jailbox-check"))
		})
	}
}

func assertWarning(t *testing.T, project string, want bool) {
	t.Helper()
	var diagnostics bytes.Buffer
	_, err := observe(t.Context(), project, []string{"origin"}, &diagnostics)
	if err != nil || strings.Contains(diagnostics.String(), "jailbox-check") != want || strings.Contains(diagnostics.String(), "ext::") {
		t.Fatal(err, diagnostics.String())
	}
}

func TestManagedCheckRemoteUpdatesOldHelperVersion(t *testing.T) {
	git, project, _ := fixture(t)
	if err := syncConfig(git, project, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	oldURL := forwardproto.RelayURL("1.2.3", forwardproto.CheckRemote)
	sandboxGit(t, git, project, "config", "remote.jailbox-check.url", oldURL)
	if err := syncConfig(git, project, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	assertCheckRemotePushURL(t, git, project, relayURL("jailbox-check"))
}

func assertCheckRemotePushURL(t *testing.T, git, project, want string) {
	t.Helper()
	url := sandboxGit(t, git, project, "remote", "get-url", "--push", "--all", "jailbox-check")
	if url != want+"\n" {
		t.Fatalf("check push URL = %q, want %q", url, want)
	}
}

func sandboxGit(t *testing.T, git, project string, args ...string) string {
	t.Helper()
	cmd := exec.Command(git, append([]string{"-C", project}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s (%v)", args, out, err)
	}
	return string(out)
}

func writeGitFixture(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func assertCheckRemoteCollisionPreservesConfig(t *testing.T, git, project, config string) {
	t.Helper()
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	err = syncConfig(git, project, []string{"origin"})
	if !errors.Is(err, ErrCheckRemoteCollision) || !strings.Contains(err.Error(), "a sandbox Git remote already uses jailbox-check") {
		t.Fatalf("collision returned %v", err)
	}
	after, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("collision modified the sandbox Git configuration")
	}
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
		"remote.origin.url":                 relayURL("origin"),
		"remote.origin.fetch":               "+refs/heads/*:refs/remotes/origin/*",
		"remote.origin.pushurl":             "",
		"remote.fork.team.url":              relayURL("fork.team"),
		"remote.percent%remote.url":         relayURL("percent%remote"),
		"protocol.ext.allow":                "always",
		"branch.main.remote":                "origin",
		"branch.main.merge":                 "refs/heads/main",
		"core.hooksPath":                    "custom-hooks",
		"remote.personal.url":               "/private/personal.git",
		"include.path":                      "unrelated-config",
		"remote.jailbox-check.url":          relayURL("jailbox-check"),
		"remote.jailbox-check.fetch":        "+refs/jailbox-none/*:refs/remotes/jailbox-check/*",
		"remote.jailbox-check.skipfetchall": "true",
		managedKey:                          "origin\nfork.team\npercent%remote\njailbox-check",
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
		managedKey:                  "origin\nreplacement\njailbox-check",
	} {
		if got := read(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if err := syncConfig(git, project, nil); err != nil {
		t.Fatal(err)
	}
	if read("remote.origin.url") != "" || read(managedKey) != "jailbox-check" || read("remote.personal.url") != "/private/personal.git" {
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

func TestHookUpdatePreservesConcurrentEdit(t *testing.T) {
	git, project, config := fixture(t)
	const changed = "[user]\nname = concurrent edit\n"
	err := updateConfig(git, project, func(file configFile) error {
		if err := file.edit("--add", permissionsHook+".command", configuredHooks[0].commandLine()); err != nil {
			return err
		}
		return os.WriteFile(config, []byte(changed), 0600)
	})
	if err == nil || !strings.Contains(err.Error(), "changed during relay preparation") {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(config); err != nil || string(data) != changed {
		t.Fatal("lost concurrent change", err)
	}
	if _, err := os.Lstat(config + ".lock"); !os.IsNotExist(err) {
		t.Fatal("left Git configuration locked", err)
	}
}

func TestPermissionsHookKeepsProjectHooks(t *testing.T) {
	permissionsCommandKey := permissionsHook + ".command"
	permissionsCommand := configuredHooks[0].commandLine
	git, project, config := fixture(t)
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
else
	exit 2
fi
`), 0700); err != nil {
		t.Fatal(err)
	}
	checkSession := func(names []string, diagnostics *bytes.Buffer) error {
		conflicts, err := observe(t.Context(), project, names, diagnostics)
		if err != nil {
			return err
		}
		return syncHooks(shim, project, conflicts, diagnostics)
	}
	synchronize := func(names []string, diagnostics *bytes.Buffer) error {
		if err := syncConfig(shim, project, names); err != nil {
			return err
		}
		return checkSession(names, diagnostics)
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
		if err := synchronize([]string{"origin"}, &diagnostics); err != nil {
			t.Fatal(err)
		}
		// Reusing a running sandbox only checks hooks. Set an old timestamp
		// so even short-lived staging files are visible on coarse filesystems.
		dir := filepath.Dir(config)
		stamp := time.Unix(1700000000, 0)
		if err := os.Chtimes(dir, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if err := checkSession([]string{"origin"}, &diagnostics); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(dir); err != nil || !info.ModTime().Equal(stamp) {
			t.Fatalf("repeat hook sync changed .git for Git %s: %v, %v", version, info, err)
		}
		var wantCommand, wantEvents string
		if version == "2.54.0" {
			wantCommand = permissionsCommand()
			wantEvents = "post-checkout\npost-merge\npost-rewrite\npost-commit"
		}
		if read(permissionsHook+".command") != wantCommand || read(permissionsHook+".event") != wantEvents {
			t.Fatalf("unexpected managed hook configuration for Git %s", version)
		}
		checkHook := configuredHooks[1]
		wantCheck, wantCheckEvent := "", ""
		if version == "2.54.0" {
			wantCheck, wantCheckEvent = checkHook.commandLine(), "pre-commit"
		}
		if read(checkHook.section+".command") != wantCheck || read(checkHook.section+".event") != wantCheckEvent {
			t.Fatalf("unexpected commit check configuration for Git %s", version)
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
		if err := synchronize([]string{"origin"}, &diagnostics); err != nil {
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
	if err := synchronize([]string{"origin"}, &diagnostics); err != nil {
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
	if err := synchronize([]string{"future"}, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if read(permissionsCommandKey) != "" || read("remote.future.url") != relayURL("future") ||
		!strings.Contains(diagnostics.String(), "advisory Git hooks were skipped") {
		t.Fatalf("installed a hook despite the include activated by the new relay URL: %s", &diagnostics)
	}
}

func TestSessionChecksDeveloperGit(t *testing.T) {
	git, project, _ := fixture(t)
	names := []string{"origin"}
	if err := syncConfig(git, project, names); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	check := func(want string) {
		t.Helper()
		diagnostics.Reset()
		_, err := observe(t.Context(), project, names, &diagnostics)
		if err != nil || strings.Contains(diagnostics.String(), "private-value") ||
			(want == "" && diagnostics.Len() != 0) || !strings.Contains(diagnostics.String(), want) {
			t.Fatal(err, diagnostics.String())
		}
	}
	check("")
	global := filepath.Join(t.TempDir(), "developer")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	writeGitFixture(t, global, "[remote \"origin\"]\n url = private-value\n pushurl = "+relayURL("origin")+"\n")
	check(`remote "origin"`)
	writeGitFixture(t, global, "[remote \"origin\"]\n pushurl = "+relayURL("origin")+"\n pushurl = private-value\n")
	check(`remote "origin"`)
	writeGitFixture(t, global, "")
	_, other, _ := fixture(t)
	if err := syncConfig(git, other, names); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_DIR", filepath.Join(project, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	check("another checkout")
	t.Setenv("GIT_WORK_TREE", project)
	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	check("another checkout")
}

func TestCheckoutCommonDirectory(t *testing.T) {
	const prefix = "/project\n/project/.git\n"
	for _, common := range []string{".git", "./.git", "/project/.git"} {
		if !matchesCheckout("/project", prefix+common+"\n") {
			t.Errorf("rejected common directory %q", common)
		}
	}
	for _, common := range []string{"../other/.git", "/other/.git", "", "unexpected\n.git"} {
		if matchesCheckout("/project", prefix+common+"\n") {
			t.Errorf("accepted common directory %q", common)
		}
	}
}

func TestFreshLaunchRemovesOldHookBeforeFailedSessionCheck(t *testing.T) {
	git, project, config := fixture(t)
	old := forwardproto.ContainerHelper + " 0.0.1 check-commit"
	sandboxGit(t, git, project, "config", "hook.jailbox-commit-check.command", old)
	sandboxGit(t, git, project, "config", "hook.jailbox-commit-check.event", "pre-commit")
	sandboxGit(t, git, project, "config", "hook.jailbox-path-permissions.command", "personal-hook")
	if err := syncConfig(git, project, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	var diagnostics bytes.Buffer
	if hooks, err := observe(t.Context(), project, []string{"origin"}, &diagnostics); err == nil || hooks != nil {
		t.Fatalf("unavailable developer Git returned %v, %v", hooks, err)
	}
	data, err := os.ReadFile(config)
	if err != nil || bytes.Contains(data, []byte("jailbox-commit-check")) || !bytes.Contains(data, []byte("personal-hook")) {
		t.Fatal("stale hook survived or developer command was lost", err)
	}
}

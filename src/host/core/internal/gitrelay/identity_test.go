package gitrelay

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestGitIdentity(t *testing.T) {
	f := newCloneFixture(t)
	global := filepath.Join(f.root, "global")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	f.write(f.root, "global", "[user]\nname = Global\nemail = global@example.invalid\n[credential]\nhelper = secret\n")
	f.write(f.root, "included", "[user]\nname = Included\n")
	f.run(f.root, "config", "--file", global, "includeIf.gitdir:"+f.project+"/.git.path", "included")
	f.run(f.project, "config", "core.fsmonitor", "touch '"+f.root+"/ran'")
	f.run(f.project, "config", "pager.config", "touch '"+f.root+"/ran'")
	f.run(f.project, "config", "alias.config", "!touch '"+f.root+"/ran'")
	f.run(f.project, "config", "user.signingkey", "secret")
	t.Setenv("GIT_DIR", filepath.Join(f.root, "wrong"))
	t.Setenv("GIT_WORK_TREE", f.root)
	t.Setenv("GIT_CONFIG", filepath.Join(f.root, "included"))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "user.name")
	t.Setenv("GIT_CONFIG_VALUE_0", "Injected")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'user.email=injected@example.invalid'")

	check := func(relay bool, want string) {
		t.Helper()
		var buf bytes.Buffer
		if err := writeIdentity(t.Context(), f.project, relay, &buf); err != nil {
			t.Fatal(err)
		}
		if want == "" {
			if buf.Len() != 0 {
				t.Fatalf("unexpected identity %q", buf.String())
			}
			return
		}
		f.write(f.root, "generated", buf.String())
		got := f.run(f.root, "config", "--file", "generated", "--null", "--list")
		if got != want {
			t.Fatalf("relay=%t: got %q, want %q", relay, got, want)
		}
	}
	const defaults = "user.name\nGlobal\x00user.email\nglobal@example.invalid\x00"
	check(true, "user.name\nIncluded\x00user.email\nglobal@example.invalid\x00")
	name := " \"a\\b\"\n[credential]\nhelper = injected\n"
	f.run(f.project, "config", "user.name", name)
	check(true, "user.name\n"+name+"\x00user.email\nglobal@example.invalid\x00")
	f.run(f.project, "config", "user.email", "project@example.invalid")
	check(true, "user.name\n"+name+"\x00user.email\nproject@example.invalid\x00")
	f.run(f.project, "config", "include.path", "../local")
	f.write(f.project, "local", "[user]\nname = Local\n")
	f.run(f.root, "config", "--file", global, "include.path", filepath.Join(f.project, "local"))
	t.Chdir(f.project)
	t.Setenv("GIT_DIR", filepath.Join(f.project, ".git"))
	check(false, defaults)
	f.write(f.project, "local", "invalid config\n")
	check(false, defaults)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(f.project, ".git", "config"))
	check(false, "")
	if err := os.Symlink(filepath.Join(f.project, ".git", "config"), global+"-link"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global+"-link")
	check(false, "")
	if _, err := os.Stat(filepath.Join(f.root, "ran")); !os.IsNotExist(err) {
		t.Fatal("configured program ran")
	}
}

func TestDirectGlobalIdentity(t *testing.T) {
	f := newCloneFixture(t)
	t.Setenv("HOME", f.root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.root, "xdg"))
	t.Setenv("GIT_CONFIG_GLOBAL", "")
	if err := os.Unsetenv("GIT_CONFIG_GLOBAL"); err != nil {
		t.Fatal(err)
	}
	xdg := filepath.Join(f.root, "xdg", "git")
	if err := os.MkdirAll(xdg, 0700); err != nil {
		t.Fatal(err)
	}
	f.write(xdg, "config", "[user]\nname = Default\nemail = xdg@example.invalid\n")
	f.write(f.root, ".gitconfig", "[user]\nname = Home\n")
	// An explicit --file alone does not prevent Git startup in a writable checkout.
	f.write(f.root, "git", "#!/bin/sh\n[ \"$(pwd -P)\" = / ] || exit 1\nexec \"$REAL_GIT\" \"$@\"\n")
	if err := os.Chmod(filepath.Join(f.root, "git"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_GIT", f.git)
	t.Setenv("PATH", f.root+":"+os.Getenv("PATH"))
	t.Chdir(f.project)
	var buf bytes.Buffer
	if err := writeIdentity(t.Context(), f.project, false, &buf); err != nil {
		t.Fatal(err)
	}
	f.write(f.root, "generated", buf.String())
	if got := f.run(f.root, "config", "--file", "generated", "--list"); got != "user.name=Home\nuser.email=xdg@example.invalid" {
		t.Fatal(got)
	}
}

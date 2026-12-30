package resources

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
)

func TestInstructionPathStatus(t *testing.T) {
	root := t.TempDir()
	existing := filepath.Join(root, "config")
	if err := os.WriteFile(existing, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{existing: "yes", filepath.Join(root, "missing"): "no", filepath.Join(existing, "child"): "unknown"} {
		var output strings.Builder
		o := operations{out: &output}
		if err := o.Instructions(t.Context(), readiness.Target{Config: path, Host: "alias"}); err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"SSH config path: " + path, "Host alias: alias", "Config path exists: " + want, "Include " + quote(path), "connection-info"} {
			if !strings.Contains(output.String(), part) {
				t.Fatal(output.String())
			}
		}
	}
}

func TestOpenSSHConfig(t *testing.T) {
	s := Credentials{`/tmp/jailbox "quoted"`, "jailbox-test", "50222", "jailbox", "http://10.240.57.2:8888"}
	block, err := s.config()
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`IdentityFile "/tmp/jailbox \"quoted\"/ssh-generation/key"`, `UserKnownHostsFile "/tmp/jailbox \"quoted\"/ssh-generation/known_hosts"`, "StrictHostKeyChecking yes", "GlobalKnownHostsFile /dev/null", "ForwardAgent no", "ForwardX11 no"} {
		if !strings.Contains(block, part) {
			t.Fatalf("missing %q in %s", part, block)
		}
	}
	file := t.TempDir() + "/config"
	writeFixture(t, file, block+"Host *\n ForwardAgent yes\n ForwardX11 yes\n", 0600)
	data, err := exec.Command("ssh", "-G", "-F", file, s.Host).Output()
	if err != nil || !strings.Contains(string(data), "forwardagent no") || !strings.Contains(string(data), "forwardx11 no") {
		t.Fatalf("effective config %s %v", data, err)
	}
	s.Proxy = ""
	if plain, err := s.config(); err != nil || plain != block {
		t.Fatal(plain, err)
	}
	s.Proxy = "http://:8888"
	if _, err := s.config(); err == nil {
		t.Fatal("accepted missing proxy host")
	}
}

func TestSSHGeneration(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := Credentials{dir + "/state", "box", "50222", "jailbox", ""}
	calls := 0
	failure := errors.New("generation failed")
	o := operations{execute: func(cmd *exec.Cmd) error {
		calls++
		if calls == 2 {
			return failure
		}
		return cmd.Run()
	}}
	if err := o.CreateSSH(t.Context(), s); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(s.Dir); err != nil || len(entries) > 0 {
		t.Fatal(entries, err)
	}
	o.execute = (*exec.Cmd).Run
	if err := o.CreateSSH(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if err := o.CreateSSH(t.Context(), s); err == nil {
		t.Fatal("replaced credentials")
	}
	if err := o.validate(t.Context(), s, s.root()); err != nil {
		t.Fatal(err)
	}
	file := s.root() + "/key"
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	info.Sys().(*syscall.Stat_t).Uid++
	if safeMetadata(info, 0600, false) {
		t.Fatal("accepted foreign SSH key")
	}
	writeFixture(t, s.root()+"/known_hosts", "wrong pin", 0600)
	if err := o.validate(t.Context(), s, s.root()); err == nil {
		t.Fatal("accepted changed pin")
	}
	if err := RemoveSSH(t.Context(), s.Dir); err != nil {
		t.Fatal(err)
	}
	if err := RequireNoSSH(t.Context(), s.Dir); err != nil {
		t.Fatal(err)
	}
}

func TestSSHFailure(t *testing.T) {
	var diagnostics, stdout strings.Builder
	failure := errors.New("SSH failed")
	var waited time.Duration
	calls := 0
	o := operations{out: &stdout, diagnostic: &diagnostics, pause: func(_ context.Context, d time.Duration) error { waited += d; return nil },
		execute: func(cmd *exec.Cmd) error {
			switch cmd.Args[0] {
			case "podman":
				if !slices.Equal(cmd.Args, []string{"podman", "logs", "box"}) || cmd.Stdout != &diagnostics || cmd.Stderr != &diagnostics {
					t.Fatal(cmd.Args)
				}
				io.WriteString(cmd.Stdout, "daemon diagnostic")
				io.WriteString(cmd.Stderr, "engine warning")
				return nil
			case "ssh":
				calls++
				if !slices.Equal(cmd.Args, []string{"ssh", "-F", "config", "-o", "ConnectTimeout=1", "box", "true"}) || cmd.Stdout != nil || cmd.Stderr != nil {
					t.Fatal(cmd.Args)
				}
				return failure
			default:
				t.Fatal(cmd.Args)
				return nil
			}
		}}
	if err := o.WaitSSH(t.Context(), readiness.Target{Config: "config", Host: "box"}); err == nil || calls != 34 || waited < 30*time.Second || !strings.Contains(diagnostics.String(), "podman logs box") || !strings.Contains(diagnostics.String(), "daemon diagnostic") || !strings.Contains(diagnostics.String(), "engine warning") || strings.Contains(stdout.String(), "logs") {
		t.Fatalf("readiness %v %q", err, diagnostics.String())
	}
	for _, url := range []string{"", "http://10.240.57.2:8888"} {
		want := "/usr/local/lib/jailbox/jailbox-container dev downloader disable"
		if url != "" {
			want = "/usr/local/lib/jailbox/jailbox-container dev downloader enable " + url
		}
		o.execute = func(cmd *exec.Cmd) error {
			if strings.Join(cmd.Args, " ") != "podman exec --env HOME=/home/jailbox box "+want || cmd.Stdout != &stdout || cmd.Stderr != &diagnostics {
				t.Fatal(cmd.Args)
			}
			return failure
		}
		if err := o.Downloader(t.Context(), "dev", "box", url); !errors.Is(err, failure) {
			t.Fatal(err)
		}
	}
}

func TestRelayStreaming(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir+"/podman", "#!/bin/sh\nprintf output\nprintf diagnostic >&2\nexit 3\n", 0700)
	t.Setenv("PATH", dir)
	var out, diagnostic strings.Builder
	o := operations{out: &out, diagnostic: &diagnostic, execute: (*exec.Cmd).Run}
	err := o.ConfigureGit(t.Context(), "dev", "box")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 3 || out.String() != "output" || diagnostic.String() != "diagnostic" {
		t.Fatalf("git-config returned %v, stdout %q stderr %q", err, out.String(), diagnostic.String())
	}
}

func TestSSHReadyOnRetry(t *testing.T) {
	var out strings.Builder
	attempts := 0
	var pauses []time.Duration
	o := operations{out: &out, diagnostic: io.Discard,
		execute: func(cmd *exec.Cmd) error {
			if cmd.Args[0] != "ssh" {
				t.Fatal(cmd.Args)
			}
			attempts++
			if attempts < 3 {
				return errors.New("not ready")
			}
			return nil
		},
		pause: func(_ context.Context, d time.Duration) error { pauses = append(pauses, d); return nil },
	}
	if err := o.WaitSSH(t.Context(), readiness.Target{Config: "config", Host: "box"}); err != nil || attempts != 3 || !slices.Equal(pauses, []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}) || !strings.Contains(out.String(), "attempt 3") {
		t.Fatal(err, attempts, pauses, out.String())
	}
}

func TestGitSessionWarning(t *testing.T) {
	for _, test := range []struct {
		response string
		err      error
		warn     bool
	}{
		{"ok\n", nil, false},
		{"", nil, true},
		{"ok\nprivate", nil, true},
		{"ok\n", context.DeadlineExceeded, true},
	} {
		var out, diagnostic strings.Builder
		o := operations{out: &out, diagnostic: &diagnostic, execute: func(cmd *exec.Cmd) error {
			if cmd.Args[0] != "ssh" || !slices.Contains(cmd.Args, "-T") || cmd.Stdin != nil || !strings.HasSuffix(cmd.Args[len(cmd.Args)-1], " dev git-session") {
				t.Fatal(cmd.Args)
			}
			io.WriteString(cmd.Stdout, test.response)
			return test.err
		}}
		err := o.GitSession(t.Context(), readiness.Target{Config: "config", Host: "box", Release: "dev"})
		if err != nil || out.Len() != 0 || strings.Contains(diagnostic.String(), "private") || strings.Contains(diagnostic.String(), "Warning:") != test.warn {
			t.Fatal(err, out.String(), diagnostic.String())
		}
	}
}

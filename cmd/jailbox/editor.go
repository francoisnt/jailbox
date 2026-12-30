package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/francoisnt/jailbox/internal/readiness"
)

type editor struct {
	extension, dir string
	domains        []string
}

var editors = map[string]editor{
	"code":   {"ms-vscode-remote.remote-ssh", ".vscode", []string{"update.code.visualstudio.com", "vscode.download.prss.microsoft.com", "main.vscode-cdn.net", "vo.msecnd.net"}},
	"codium": {"jeanp413.open-remote-ssh", ".vscode-oss", []string{"github.com", "githubusercontent.com"}},
}

func editorCommand(ctx context.Context, mode string, args ...string) *exec.Cmd {
	dir := filepath.Join(os.Getenv("HOME"), editors[mode].dir, "extensions")
	cmd := childCommand(ctx, mode, append([]string{"--extensions-dir", dir}, args...)...)
	cmd.Stdin, cmd.Stderr = os.Stdin, os.Stderr
	return cmd
}

func selectEditor(ctx context.Context, mode string) (string, error) {
	selection := "file EDITOR=" + mode
	if mode == "" {
		selection = "automatic discovery (codium, then code)"
		for _, candidate := range []string{"codium", "code"} {
			if _, err := exec.LookPath(candidate); err == nil {
				mode = candidate
				break
			}
		}
		if mode == "" {
			return "", errors.New("automatic discovery (codium, then code); resolved editor: none; missing binaries: codium, code; Remote SSH inventory cannot be checked")
		}
	}
	cmd := editorCommand(ctx, mode, "--list-extensions")
	var problems []string
	for _, entry := range []struct{ name, path string }{{"home", os.Getenv("HOME")}, {"state home", stateHome()}} {
		if !filepath.IsAbs(entry.path) || control.MatchString(entry.path) || !utf8.ValidString(entry.path) {
			problems = append(problems, "profile "+entry.name+" must be an absolute, control-free UTF-8 path")
		}
	}
	extension := editors[mode].extension
	if cmd.Err != nil {
		problems = append(problems, "missing executable "+mode+"; cannot check required extension "+extension)
	} else if data, err := cmd.Output(); err != nil {
		problems = append(problems, "extension inventory failed; required extension "+extension+" could not be verified")
	} else if !slices.Contains(strings.Split(string(data), "\n"), extension) {
		problems = append(problems, "missing required extension "+extension+" in "+cmd.Args[2])
	}
	if len(problems) > 0 {
		return "", fmt.Errorf("%s; resolved editor: %s\n  %s", selection, cmd.Path, strings.Join(problems, "\n  "))
	}
	return mode, nil
}

func warnWatchLimit(ctx context.Context, c connection, out io.Writer) {
	if c["ssh_config"] == "" || c["ssh_host"] == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-n", "-F", c["ssh_config"], "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", "-o", "ServerAliveInterval=3", "-o", "ServerAliveCountMax=1", c["ssh_host"], "cat /proc/sys/fs/inotify/max_user_watches")
	cmd.WaitDelay = time.Second
	data := readiness.Buffer{Limit: readiness.OutputLimit}
	diagnostic := readiness.Buffer{Limit: readiness.OutputLimit}
	cmd.Stdout, cmd.Stderr = &data, &diagnostic
	if err := cmd.Run(); err != nil || data.Extra || diagnostic.Extra {
		return
	}
	limit := strings.TrimRight(string(data.Bytes()), "\n")
	n, err := strconv.ParseUint(limit, 10, 64)
	if err != nil || len(limit) > 10 || n >= 524288 {
		return
	}
	fmt.Fprintf(out, "⚠️  fs.inotify.max_user_watches is %s in the container; VSCodium/VS Code Remote SSH may be unable to watch workspace file changes.\n   On the Linux host running Podman (the Podman VM on macOS), set fs.inotify.max_user_watches=524288 in /etc/sysctl.d/60-jailbox-inotify.conf and run sudo sysctl --system.\n", limit)
}

func openEditor(ctx context.Context, project, mode string, c connection) error {
	warnWatchLimit(ctx, c, os.Stderr)
	profile := filepath.Join(stateHome(), "jailbox", "editor-profiles", c["project_id"])
	if withinProject(project, profile) {
		return errors.New("unsafe editor profile path")
	}
	if err := writeSettings(profile, c["ssh_config"]); err != nil {
		return fmt.Errorf("could not publish editor settings at %s: %w", filepath.Join(profile, "User", "settings.json"), err)
	}
	cmd := editorCommand(ctx, mode, "--user-data-dir", profile, "--remote", "ssh-remote+"+c["ssh_host"], c["remote_path"])
	cmd.Stdout = os.Stdout
	return cmd.Run()
}

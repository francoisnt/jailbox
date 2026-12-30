package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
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

// Run both advisory checks in one SSH session. Keep image settings out of
// the system utilities, but treat even their output as untrusted. The musl
// loader prints its banner on stderr and exits nonzero without a program.
const editorProbe = `read -r watches </proc/sys/fs/inotify/max_user_watches || watches=
printf '%s\0' "$watches"
unset LD_PRELOAD LD_LIBRARY_PATH
export PATH=/usr/bin:/bin
if [[ -f /etc/alpine-release ]]; then
    /lib/ld-musl-*.so.1 --version 2>&1 || :
elif libc=$(getconf GNU_LIBC_VERSION) && arch=$(uname -m); then
    printf '%s %s\n' "$libc" "$arch"
fi`

func warnEditor(ctx context.Context, c connection, mode string, out io.Writer) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh", "-n", "-F", c["ssh_config"], "-o", "BatchMode=yes", "-o", "ConnectTimeout=3", "-o", "ServerAliveInterval=3", "-o", "ServerAliveCountMax=1", c["ssh_host"], editorProbe)
	cmd.WaitDelay = time.Second
	data := readiness.Buffer{Limit: readiness.OutputLimit}
	cmd.Stdout = &data
	var libc string
	if err := cmd.Run(); err == nil {
		limit, rest, ok := strings.Cut(string(data.Bytes()), "\x00")
		if ok {
			warnWatchLimit(limit, out)
			if !data.Extra {
				libc = rest
			}
		}
	}
	warnLibc(mode, libc, out)
}

var glibcReport = regexp.MustCompile(`^glibc ([0-9]{1,3})\.([0-9]{1,3}) (x86_64|aarch64)\n$`)
var muslReport = regexp.MustCompile(`^musl libc \((?:x86_64|aarch64)\)\nVersion ([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\n`)

func warnLibc(mode, report string, out io.Writer) {
	// Both server checks require 2.28. VSCodium's x64 native file
	// watcher also links against GLIBC_2.30.
	if match := glibcReport.FindStringSubmatch(report); match != nil {
		major, _ := strconv.Atoi(match[1])
		minor, _ := strconv.Atoi(match[2])
		const server, sqlite, watcher = 28, 29, 30
		if major < 2 || major == 2 && minor < server {
			fmt.Fprintf(out, "Warning: image has glibc %d.%d. The editor server needs glibc 2.%d or newer. Use a newer image or a terminal session.\n", major, minor, server)
		} else if mode == "codium" && match[3] == "x86_64" && major == 2 && minor < watcher {
			fmt.Fprintf(out, "Warning: image has glibc 2.%d. VSCodium's file watcher needs glibc 2.%d or newer.", minor, watcher)
			if minor < sqlite {
				fmt.Fprintf(out, " Its SQLite module needs 2.%d or newer.", sqlite)
			}
			fmt.Fprintln(out)
		}
		return
	}
	if match := muslReport.FindStringSubmatch(report); match != nil {
		major, _ := strconv.Atoi(match[1])
		minor, _ := strconv.Atoi(match[2])
		patch, _ := strconv.Atoi(match[3])
		minimum := []int{1, 2, 3}
		if mode == "code" {
			fmt.Fprintln(out, "Warning: VS Code Remote SSH does not support Alpine musl. Use EDITOR=codium or a terminal session.")
		} else if slices.Compare([]int{major, minor, patch}, minimum) < 0 {
			fmt.Fprintf(out, "Warning: image has musl %d.%d.%d. VSCodium needs musl %d.%d.%d or newer on Alpine.\n", major, minor, patch, minimum[0], minimum[1], minimum[2])
		}
		return
	}
	fmt.Fprintln(out, "Warning: could not identify the image's C library. The editor server may not work.")
}

func warnWatchLimit(limit string, out io.Writer) {
	n, err := strconv.ParseUint(limit, 10, 64)
	if err != nil || len(limit) > 10 || n >= 524288 {
		return
	}
	fmt.Fprintf(out, "⚠️  fs.inotify.max_user_watches is %0*d in the container; VSCodium/VS Code Remote SSH may be unable to watch workspace file changes.\n   On the Linux host running Podman (the Podman VM on macOS), set fs.inotify.max_user_watches=524288 in /etc/sysctl.d/60-jailbox-inotify.conf and run sudo sysctl --system.\n", len(limit), n)
}

func openEditor(ctx context.Context, project, mode string, c connection) error {
	warnEditor(ctx, c, mode, os.Stderr)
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

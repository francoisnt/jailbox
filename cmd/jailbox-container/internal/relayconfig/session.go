package relayconfig

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/processexit"
	"github.com/francoisnt/jailbox/internal/readiness"
)

// Observe runs in the noninteractive SSH session. Never pass Git output to
// diagnostics. Configuration and resolved addresses may contain credentials.
func Observe(diagnostics io.Writer) (map[string]bool, error) {
	names, err := remoteNames()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return observe(ctx, forwardproto.Project, names, diagnostics)
}

func observe(ctx context.Context, project string, names []string, diagnostics io.Writer) (map[string]bool, error) {
	run := func(args ...string) ([]byte, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = project
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.WaitDelay = 250 * time.Millisecond
		out := readiness.Buffer{Limit: readiness.OutputLimit}
		stderr := readiness.Buffer{Limit: 1}
		cmd.Stdout, cmd.Stderr = &out, &stderr
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		pid := cmd.Process.Pid
		observed := processexit.WaitContext(ctx, pid, func() error { return syscall.Kill(-pid, syscall.SIGKILL) })
		err := cmd.Wait()
		if observed != nil {
			return nil, observed
		}
		if err != nil && len(stderr.Bytes()) > 0 {
			// Only a silent exit 1 can mean a hook was absent.
			return nil, errors.New("sandbox Git command failed")
		}
		if out.Extra {
			return nil, errors.New("oversized Git response")
		}
		return out.Bytes(), err
	}
	paths, err := run("rev-parse", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	if err != nil {
		fmt.Fprintln(diagnostics, "Warning: could not identify the sandbox Git checkout.")
		return nil, err
	}
	if !matchesCheckout(project, string(paths)) {
		fmt.Fprintln(diagnostics, "Warning: sandbox Git uses another checkout or repository. Check your Git settings before pushing.")
	}
	conflicts := make(map[string]bool)
	for _, hook := range configuredHooks {
		commands, err := run("config", "--includes", "--null", "--get-all", hook.section+".command")
		var exit *exec.ExitError
		if err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1 && len(commands) == 0) {
			return nil, err
		}
		if len(commands) > 0 {
			conflicts[hook.section] = hook.hasForeignCommand(strings.Split(strings.TrimSuffix(string(commands), "\x00"), "\x00"))
		}
	}
	var failure error
	for _, name := range append(names, forwardproto.CheckRemote) {
		want := relayURL(name) + "\n"
		fetch, fetchErr := run("remote", "get-url", name)
		push, pushErr := run("remote", "get-url", "--push", "--all", name)
		if fetchErr != nil || pushErr != nil {
			failure = errors.New("Git destination check failed")
		}
		redirected := string(fetch) != want || len(push) == 0
		for address := range strings.Lines(string(push)) {
			if address != want {
				redirected = true
			}
		}
		if fetchErr != nil || pushErr != nil || redirected {
			fmt.Fprintf(diagnostics, "Warning: sandbox Git remote %q may fetch or push outside the relay. Check its destinations before use.\n", name)
		}
		if ctx.Err() != nil {
			return conflicts, ctx.Err()
		}
	}
	return conflicts, failure
}

// Git can report the common directory relative to the command's working
// directory. Older image versions lack --path-format=absolute.
func matchesCheckout(project, paths string) bool {
	dir := filepath.Join(project, ".git")
	common, ok := strings.CutPrefix(paths, project+"\n"+dir+"\n")
	common = strings.TrimSuffix(common, "\n")
	if !ok || common == "" || strings.Contains(common, "\n") {
		return false
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(project, common)
	}
	return common == dir
}

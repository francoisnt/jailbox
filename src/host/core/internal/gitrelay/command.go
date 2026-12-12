package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/pathpolicy"

	"golang.org/x/sys/unix"
)

// StateHome returns the directory holding jailbox state, as core derives it.
func StateHome() (string, error) {
	if home := os.Getenv("XDG_STATE_HOME"); home != "" {
		return home, nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("HOME is required to find jailbox state")
	}
	return filepath.Join(home, ".local", "state"), nil
}

// hostGit finds host Git when no launch-selected executable is supplied.
func hostGit() string {
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	if git, err = filepath.Abs(git); err != nil {
		return ""
	}
	return git
}

// Run dispatches the private Git relay operations of the jailbox-core program.
func Run(operation string, args []string) error {
	unix.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	count := map[string]int{
		"git-detect": 2, "git-clone": 3, "git-hidden": 2, "git-prepare": 10, "git-transfer": 3, "git-proc-receive": 0,
		"git-clean": 1, "git-quiesce": 1, "git-review-uninstall": 0, "git-validate-remotes": 2,
	}
	want, ok := count[operation]
	if !ok || len(args) < want || (operation != "git-prepare" && operation != "git-clone" &&
		operation != "git-hidden" && operation != "git-transfer" && len(args) != want) {
		return errors.New("invalid Git relay operation or arguments")
	}
	switch operation {
	case "git-detect":
		result, err := Detect(ctx, args[0], args[1])
		if err != nil {
			return err
		}
		_, err = fmt.Println(result)
		return err
	case "git-hidden":
		return ValidateHiddenPaths(ctx, args[1], args[0], "", args[2:])
	case "git-validate-remotes":
		_, err := hostRemoteNames(ctx, args[1], args[0])
		return err
	case "git-clone":
		return PrepareSandboxClone(ctx, args[0], args[1], args[2], os.Stderr, args[3:]...)
	case "git-prepare":
		// relay-dir git project project-id mode project-config container
		// ssh-config server-dir core [allow...]; path policy on stdin.
		mode, err := ParseMode(args[4])
		if err != nil {
			return err
		}
		if args[5] != "true" && args[5] != "false" {
			return errors.New("invalid GIT_RELAY_PROJECT_CONFIG (expected exactly true or false)")
		}
		allow, err := ParseAllow(args[10:])
		if err != nil {
			return err
		}
		declarations, err := pathpolicy.ReadPolicy(os.Stdin)
		if err != nil {
			return err
		}
		commit, err := PrepareLaunch(ctx, args[0], args[1], args[2], LaunchSettings{
			Mode: mode, ProjectConfig: args[5] == "true", Allow: allow, ProjectID: args[3],
			Container: args[6], SSHConfig: args[7], ServerDir: args[8], Core: args[9], Policy: declarations.PathPolicy,
		}, os.Stderr)
		if err != nil {
			return err
		}
		_, err = fmt.Println(commit)
		return err
	case "git-transfer":
		if len(args) > 4 || len(args) == 4 && (args[1] != forwardproto.CheckRemote || args[2] != "git-receive-pack") {
			return errors.New("invalid Git check transfer arguments")
		}
		// Only the forwarding worker holds the write end. Its death or
		// disconnect cancels the operation even during forced retirement.
		unix.CloseOnExec(3)
		unix.CloseOnExec(4)
		admission := os.NewFile(4, "Git relay lifecycle admission")
		defer admission.Close()
		lifetime := os.NewFile(3, "Git relay request lifetime")
		defer lifetime.Close()
		go func() {
			var unused [1]byte
			_, _ = lifetime.Read(unused[:])
			cancel()
		}()
		return Transfer(ctx, args[0], args[1], args[2], os.Stdin, os.Stdout, os.Stderr, args[3:]...)
	case "git-proc-receive":
		return ProcReceive(ctx, os.Stdin, os.Stdout)
	case "git-quiesce":
		return Quiesce(ctx, args[0], os.Stderr)
	case "git-clean":
		return RemoveReview(ctx, args[0], hostGit(), os.Stderr)
	case "git-review-uninstall":
		stateHome, err := StateHome()
		if err != nil {
			return err
		}
		return UninstallReviews(ctx, stateHome, hostGit(), os.Stdin, os.Stdout)
	}
	return errors.New("unknown Git relay operation")
}

// IsOperation reports whether jailbox-core should dispatch to Run.
func IsOperation(operation string) bool {
	return strings.HasPrefix(operation, "git-")
}

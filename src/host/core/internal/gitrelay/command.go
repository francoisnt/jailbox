package gitrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"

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
func Run(operation string, args []string) (resultErr error) {
	defer func() { resultErr = storageError(resultErr) }()
	unix.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	count := map[string]int{
		"git-scope": 5, "git-detect": 1, "git-clone": 3, "git-hidden": 2, "git-prepare": 10, "git-transfer": 3, "git-proc-receive": 0,
		"git-review-prepare": 2, "git-review-apply": 5,
		"git-clean": 1, "git-quiesce": 1, "git-review-uninstall": 0, "git-validate-remotes": 2,
	}
	want, ok := count[operation]
	if !ok || len(args) < want || (operation != "git-prepare" && operation != "git-clone" &&
		operation != "git-hidden" && operation != "git-review-prepare" && operation != "git-transfer" && operation != "git-clean" && len(args) != want) {
		return errors.New("invalid Git relay operation or arguments")
	}
	switch operation {
	case "git-scope":
		inputs, err := hostinputs.InspectGit(ctx, args[1], args[0], args[2] == "true", args[3] == "direct")
		if err != nil {
			return err
		}
		digest := hostinputs.GitDigest(inputs)
		if args[4] != "" {
			state, err := OpenStateLayout(args[4])
			if err != nil {
				return err
			}
			m, err := state.readActiveManifest()
			if err != nil {
				return err
			}
			if m.Scope != digest || m.ProjectConfig != (args[2] == "true") || string(m.Mode) != args[3] {
				return errScope
			}
		}
		_, err = fmt.Println(digest)
		return err
	case "git-detect":
		git := hostGit()
		if git != "" {
			resolved, err := filepath.EvalSymlinks(git)
			if err != nil || strings.ContainsAny(resolved, "\r\n") {
				return errors.New("could not resolve Git executable; check PATH")
			}
			git = resolved
		}
		result, err := Detect(ctx, args[0], git)
		if result == "relay" {
			result = git
		}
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
		allow, err := hostinputs.ParseAllow(args[10:])
		if err != nil {
			return err
		}
		declarations, err := pathpolicy.ReadPolicy(os.Stdin)
		if err != nil {
			return err
		}
		commit, err := PrepareLaunch(ctx, args[0], args[1], args[2], LaunchSettings{
			ExpectedScope: os.Getenv("JAILBOX_LAUNCH_GIT_SCOPE"), Mode: mode, ProjectConfig: args[5] == "true", Allow: allow, ProjectID: args[3],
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
	case "git-review-prepare":
		project := reviewProject{relayDir: args[0], root: args[1]}
		var branch string
		if len(args) > 3 {
			return errors.New("invalid Git review preparation arguments")
		}
		if len(args) == 3 {
			branch = args[2]
			if branch == "" {
				return errors.New("the sandbox branch name is empty")
			}
		}
		prepared, err := project.prepare(ctx, branch, os.Stderr)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(prepared)
	case "git-review-apply":
		project := reviewProject{relayDir: args[0], root: args[1]}
		err := project.apply(ctx, args[2], args[3], args[4], os.Stderr)
		result := reviewprotocol.Result{Result: reviewprotocol.Applied, Message: "review approval recorded"}
		var refusal reviewAgain
		if errors.As(err, &refusal) {
			result = reviewprotocol.Result{Result: reviewprotocol.ReviewAgain, Message: refusal.Error()}
		} else if err != nil {
			return err
		}
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return err
		}
		if err != nil {
			return ExitStatus(1)
		}
		return nil
	case "git-clean":
		retireLaunch := len(args) == 2 && args[1] == "--retire-launch"
		if len(args) != 1 && !retireLaunch {
			return errors.New("invalid Git relay cleanup arguments")
		}
		return RemoveReview(ctx, args[0], hostGit(), retireLaunch, os.Stderr)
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

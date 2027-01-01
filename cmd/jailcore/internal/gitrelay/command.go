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
	return home + "/" + hostinputs.DefaultStateDir, nil
}

// HostGit finds host Git when no launch-selected executable is supplied.
func HostGit() string {
	git, err := exec.LookPath("git")
	if err != nil {
		return ""
	}
	if git, err = filepath.Abs(git); err != nil {
		return ""
	}
	return git
}

// Run dispatches the private Git relay operations of the jailcore program.
func Run(operation string, args []string) (resultErr error) {
	defer func() { resultErr = storageError(resultErr) }()
	unix.Umask(0077)
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	switch operation {
	case "git-transfer":
		if len(args) < 3 || len(args) > 4 || len(args) == 4 && (args[1] != forwardproto.CheckRemote || args[2] != "git-receive-pack") {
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
		if len(args) != 0 {
			return errors.New("invalid proc-receive arguments")
		}
		return ProcReceive(ctx, os.Stdin, os.Stdout)
	case "git-review-uninstall":
		if len(args) != 0 {
			return errors.New("invalid uninstall arguments")
		}
		stateHome, err := StateHome()
		if err != nil {
			return err
		}
		return UninstallReviews(ctx, stateHome, HostGit(), os.Stdin, os.Stdout)
	}
	return errors.New("unknown Git relay operation")
}

// PrepareReview and ApplyReview run in the public command's context.
func PrepareReview(ctx context.Context, dir, root, branch string) (resultErr error) {
	defer func() { resultErr = storageError(resultErr) }()
	old := unix.Umask(0077)
	defer unix.Umask(old)
	project := reviewProject{relayDir: dir, root: root}
	prepared, err := project.prepare(ctx, branch, os.Stderr)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(prepared)
}

// ReviewRequest identifies the retained review the host chose to approve.
type ReviewRequest struct {
	Branch, Candidate, Token string
}

func ApplyReview(ctx context.Context, dir, root string, request ReviewRequest) (resultErr error) {
	defer func() { resultErr = storageError(resultErr) }()
	old := unix.Umask(0077)
	defer unix.Umask(old)
	project := reviewProject{relayDir: dir, root: root}
	err := project.apply(ctx, request, os.Stderr)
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
}

func Select(ctx context.Context, project string) (string, error) {
	git := HostGit()
	if git != "" {
		resolved, err := filepath.EvalSymlinks(git)
		if err != nil || strings.ContainsAny(resolved, "\r\n") {
			return "", errors.New("could not resolve Git executable; check PATH")
		}
		git = resolved
	}
	_, err := detectCheckout(ctx, git, project, false)
	if err != nil {
		return "", err
	}
	return git, nil
}
func ValidateRemotes(ctx context.Context, git, project string) error {
	_, err := hostRemoteNames(ctx, git, project)
	if err != nil {
		return fmt.Errorf("Git relay: %w", err)
	}
	return nil
}
func Scope(ctx context.Context, git, project string, projectConfig bool, mode Mode, existing string) (string, error) {
	inputs, err := hostinputs.InspectGit(ctx, git, project, projectConfig, mode == ModeDirect)
	if err != nil {
		return "", err
	}
	digest := hostinputs.GitDigest(inputs)
	if existing != "" {
		state, err := OpenStateLayout(existing)
		if err != nil {
			return "", err
		}
		m, err := state.launchSettings()
		if err == nil {
			err = m.loadSession()
		}
		if err != nil {
			return "", err
		}
		if m.Scope != digest || m.ProjectConfig != projectConfig || m.Mode != mode {
			return "", errScope
		}
	}
	return digest, nil
}

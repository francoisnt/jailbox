package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/francoisnt/jailbox/host/core/internal/compatibility"
	"github.com/francoisnt/jailbox/host/core/internal/configuration"
	"github.com/francoisnt/jailbox/host/core/internal/forwarding"
	"github.com/francoisnt/jailbox/host/core/internal/gitrelay"
	"github.com/francoisnt/jailbox/host/core/internal/inventory"
	hostpathpolicy "github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
	"github.com/francoisnt/jailbox/host/core/internal/readiness"
	"github.com/francoisnt/jailbox/host/core/internal/resources"
	"github.com/francoisnt/jailbox/host/core/internal/sshport"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// Bash ignores HUP, INT and TERM together during rollback. Go preserves
// inherited ignores for HUP and INT but installs its own TERM handler.
// Restore the whole set for both this helper and its children.
func operationContext() (context.Context, context.CancelFunc) {
	if signal.Ignored(syscall.SIGHUP) && signal.Ignored(syscall.SIGINT) {
		signal.Ignore(syscall.SIGTERM)
		return context.WithCancel(context.Background())
	}
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
}

func main() {
	if filepath.Base(os.Args[0]) == "git-remote-jailbox" {
		// Git runs remote helpers by name. The helper is this program, linked
		// as git-remote-jailbox beside the jailbox command.
		directory, err := os.Getwd()
		var stateHome string
		if err == nil {
			stateHome, err = gitrelay.StateHome()
		}
		if err == nil {
			ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
			err = gitrelay.RunReviewHelper(ctx, os.Args[1:], directory, stateHome,
				os.Stdin, os.Stdout, os.Stderr)
			cancel()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		return
	}
	args := os.Args[1:]
	if len(args) < 2 {
		os.Exit(2)
	}
	if err := buildversion.Check(args[0]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	var err error
	switch args[1] {
	case "inventory":
		ctx, cancel := operationContext()
		err = inventory.Run(ctx, args[2:])
		cancel()
	case "resource":
		ctx, cancel := operationContext()
		err = resources.Run(ctx, args[0], args[2:])
		cancel()
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(exit.ExitCode())
		}
	case "launch-inputs":
		if len(args) != 12 {
			err = errors.New("invalid launch input arguments")
			break
		}
		project, provider, recipient := args[2], args[3], args[4]
		pair, readErr := hostinputs.SetupPair(project, provider, recipient, args[5], args[6])
		if readErr != nil {
			err = readErr
			break
		}
		workspace, readErr := hostinputs.Workspace(project, args[8])
		if readErr != nil {
			err = readErr
			break
		}
		if (workspace == "clone") != (args[11] == "true") {
			err = errors.New("workspace changed before launch. Review it and launch again")
			break
		}
		_, err = fmt.Println(hostinputs.Digest(project, workspace, pair, args[7], args[8], args[9], args[10]))
	case "version":
		return
	case "digest-policy", "observe-project", "network-policy", "container-policy", "ssh-container", "ssh-publication":
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		err = compatibility.Run(ctx, args[1], args[2:], os.Stdin, os.Stdout)
		cancel()
	case "select-ssh-port", "check-ssh-port", "store-ssh-port":
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		err = sshport.Run(ctx, args[1], args[2:], os.Stdout, os.Stderr)
		cancel()
	case "readiness":
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		err = readiness.Run(ctx, args[0], args[2:], os.Stdout, os.Stderr)
		cancel()
	case "project-identity", "project-boundary", "config-load", "config-readonly", "config-policy", "config-digest", "build-inputs", "setup-check", "setup-interpreter", "setup-generation":
		err = configuration.Run(args[0], args[1], args[2:], os.Stdout)
	case "path-policy-file":
		if len(args) != 8 {
			err = errors.New("invalid path-policy-file arguments")
		} else {
			err = hostpathpolicy.PublishFile(os.Stdin, os.Stderr, args[2], args[3], args[4], args[5], args[6], args[7])
		}
	case "encode":
		if len(args) < 3 {
			os.Exit(2)
		}
		var frame string
		frame, err = argv.Encode(args[2], args[3:])
		if err == nil {
			_, err = fmt.Fprint(os.Stdout, frame)
		}
	default:
		if gitrelay.IsOperation(args[1]) {
			err = gitrelay.Run(args[1], args[2:])
			var status gitrelay.ExitStatus
			if errors.As(err, &status) {
				os.Exit(int(status))
			}
			if err != nil {
				err = fmt.Errorf("Git relay: %w", err)
			}
		} else if err = forwarding.Run(args[1], args[2:]); err != nil {
			err = fmt.Errorf("Git relay transport: %w", err)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

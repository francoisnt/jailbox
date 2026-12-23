//go:build jailbox_matrix

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"github.com/francoisnt/jailbox/host/core/internal/commands"
	"github.com/francoisnt/jailbox/host/core/internal/compatibility"
	"github.com/francoisnt/jailbox/host/core/internal/configuration"
	"github.com/francoisnt/jailbox/host/core/internal/gitrelay"
	hostpathpolicy "github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/host/core/internal/resources"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

// Launch rollback ignores HUP, INT and TERM together. Go preserves
// inherited ignores for HUP and INT but installs its own TERM handler.
// Restore the whole set for both this helper and its children.
func operationContext() (context.Context, context.CancelFunc) {
	if signal.Ignored(syscall.SIGHUP) && signal.Ignored(syscall.SIGINT) {
		signal.Ignore(syscall.SIGTERM)
		return context.WithCancel(context.Background())
	}
	return signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
}

// Resource and relay setup probes for the remaining external fixtures.
func private(args []string) error {
	var err error
	switch args[1] {
	case "resource":
		ctx, cancel := operationContext()
		if len(args) < 3 {
			cancel()
			return errors.New("missing fixture operation")
		}
		err = resources.New(podman.CLI{}, (*exec.Cmd).Run, os.Stdout).Do(ctx, args[0], args[2], args[3:]...)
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
		digest, readErr := commands.FixtureDigest(args[2:])
		if readErr != nil {
			return readErr
		}
		_, err = fmt.Println(digest)
	case "container-policy":
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		err = compatibility.Run(ctx, args[1], args[2:], os.Stdin, os.Stdout)
		cancel()
	case "project-identity", "config-load", "config-policy", "config-digest", "build-inputs":
		err = configuration.Run(args[0], args[1], args[2:], os.Stdout)
	case "path-policy-file":
		if len(args) != 8 {
			err = errors.New("invalid path-policy-file arguments")
		} else {
			err = hostpathpolicy.PublishFile(os.Stdin, os.Stderr, args[2], args[3], args[4], args[5], args[6], args[7])
		}

	case "git-scope", "git-clone", "git-prepare":
		ctx, cancel := operationContext()
		defer cancel()
		return relayFixture(ctx, args[1], args[2:])
	default:
		return service(args)
	}
	return err
}

func relayFixture(ctx context.Context, op string, args []string) error {
	syscall.Umask(0077)
	switch op {
	case "git-scope":
		if len(args) != 5 {
			return errors.New("invalid scope fixture")
		}
		digest, err := gitrelay.Scope(ctx, args[1], args[0], args[2] == "true", args[3], args[4])
		if err != nil {
			return err
		}
		_, err = fmt.Println(digest)
		return err
	case "git-clone":
		if len(args) < 3 {
			return errors.New("invalid clone fixture")
		}
		return gitrelay.PrepareSandboxClone(ctx, args[0], args[1], args[2], os.Stderr, args[3:]...)
	case "git-prepare":
		if len(args) < 10 {
			return errors.New("invalid launch fixture")
		}
		// relay-dir git project project-id mode project-config container
		// ssh-config server-dir core [allow...]; path policy on stdin.
		mode, err := gitrelay.ParseMode(args[4])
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
		commit, err := gitrelay.PrepareLaunch(ctx, args[0], args[1], args[2], gitrelay.LaunchSettings{
			ExpectedScope: os.Getenv("JAILBOX_LAUNCH_GIT_SCOPE"), Mode: mode, ProjectConfig: args[5] == "true", Allow: allow, ProjectID: args[3],
			Container: args[6], SSHConfig: args[7], ServerDir: args[8], Core: args[9], Policy: declarations.PathPolicy,
		}, os.Stderr)
		if err != nil {
			return err
		}
		_, err = fmt.Println(commit)
		return err

	}
	return errors.New("unknown relay fixture")
}

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/commands"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/forwarding"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/service"
	"github.com/francoisnt/jailbox/internal/buildversion"
)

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
	if len(args) == 0 || args[0] != service.Command {
		os.Exit(commands.Run(args))
	}
	args = args[1:]
	if len(args) < 2 {
		os.Exit(2)
	}
	if err := buildversion.Check(args[0]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	if err := serve(args); err != nil {
		var status gitrelay.ExitStatus
		if errors.As(err, &status) {
			os.Exit(int(status))
		}
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

// Only operations with their own process lifetime belong here.
func serve(args []string) error {
	switch args[1] {
	case "git-transfer", "git-proc-receive", "git-review-uninstall":
		if err := gitrelay.Run(args[1], args[2:]); err != nil {
			return fmt.Errorf("Git relay: %w", err)
		}
	default:
		if err := forwarding.Run(args[1], args[2:]); err != nil {
			return fmt.Errorf("Git relay transport: %w", err)
		}
	}
	return nil
}

package resources

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/francoisnt/jailbox/host/core/internal/fault"
)

func (o operations) relaySession(ctx context.Context, release, config, host, op string) error {
	run := func() error {
		return o.sessionCommand(ctx, config, host, "/usr/local/lib/jailbox/jailbox-container "+release+" "+op)
	}
	switch op {
	case "git-config":
		return fault.Do("sandbox-local-remote-configuration", run)
	case "reconcile-permissions":
		return run()
	default:
		return invalid
	}
}

func forwardingState(dir, container string, active bool) (string, error) {
	if err := statePath(dir); err != nil {
		return "", err
	}
	_, err := os.Lstat(dir + "/forwarding")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("could not inspect host forwarding state: %w", err)
	}
	if err != nil {
		if active && container != "absent" {
			return "unavailable", nil
		}
		return "absent", nil
	}
	if container == "retire" {
		return "retire", nil
	}
	if !active || container == "absent" {
		return "orphaned", nil
	}
	switch container {
	case "running":
		return "check", nil
	case "stopped", "exited":
		return "recover", nil
	}
	return "unavailable", nil
}

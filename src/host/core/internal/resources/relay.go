package resources

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/francoisnt/jailbox/host/core/internal/fault"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/readiness"
)

func (o operations) management(ctx context.Context, release, host string, args ...string) error {
	command := []string{"exec", "--env", "HOME=/home/jailbox", host, forwardproto.ContainerHelper, release}
	return o.command(ctx, o.out, o.diagnostic, "podman", append(command, args...)...)
}

func (o operations) relaySession(ctx context.Context, release, config, host, op string) error {
	run := func() error {
		return o.management(ctx, release, host, op)
	}
	switch op {
	case "git-session":
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		result := readiness.Buffer{Limit: 3}
		err := o.command(check, &result, o.diagnostic, "ssh", "-F", config, "-T", "-o", "ConnectTimeout=3", host,
			forwardproto.ContainerHelper+" "+release+" git-session")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || result.Extra || string(result.Bytes()) != "ok\n" {
			fmt.Fprintln(o.diagnostic, "Warning: could not verify the sandbox Git checkout and relay destinations. Check your Git settings before pushing.")
		}
		return nil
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

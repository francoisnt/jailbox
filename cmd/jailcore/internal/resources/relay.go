package resources

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	batch "github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/readiness"
)

func (o operations) management(ctx context.Context, release, host string, args ...string) error {
	command := []string{"exec", "--env", "HOME=/home/jailbox", host, forwardproto.ContainerHelper, release}
	return o.command(ctx, o.out, o.diagnostic, "podman", append(command, args...)...)
}

func (o operations) ConfigureGit(ctx context.Context, release, host string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fault.Do("sandbox-local-remote-configuration", func() error { return o.management(ctx, release, host, "git-config") })
}

func (o operations) ReconcilePermissions(ctx context.Context, release, host string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.management(ctx, release, host, "reconcile-permissions", "--launch")
}

func (o operations) GitSession(ctx context.Context, target batch.Target) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	check, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	result := readiness.Buffer{Limit: 3}
	err := o.command(check, &result, o.diagnostic, "ssh", "-F", target.Config, "-T", "-o", "ConnectTimeout=3", target.Host,
		forwardproto.ContainerHelper+" "+target.Release+" git-session")
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || result.Extra || string(result.Bytes()) != "ok\n" {
		fmt.Fprintln(o.diagnostic, "Warning: could not verify the sandbox Git checkout and relay destinations. Check your Git settings before pushing.")
	}
	return nil
}

func ForwardingExists(ctx context.Context, dir string) (bool, error) {
	if err := CheckPath(ctx, dir); err != nil {
		return false, err
	}
	_, err := os.Lstat(dir + "/forwarding")
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("could not inspect host forwarding state: %w", err)
	}
	return true, nil
}

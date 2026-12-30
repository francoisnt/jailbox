// Package resources implements individual operations. Lifecycle commands own
// ordering, attempts, and rollback of published resources.
package resources

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

type operations struct {
	engine          podman.Mutable
	execute         func(*exec.Cmd) error
	out, diagnostic io.Writer
	pause           func(context.Context, time.Duration) error
}

func pause(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return nil
	}
}

// Commands with sandbox-controlled output must stream it, discard it, or
// explicitly bound what they retain.
func (o operations) command(ctx context.Context, out, diagnostic io.Writer, program string, args ...string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Stdout, cmd.Stderr = out, diagnostic
	return o.execute(cmd)
}

func (o operations) mutate(ctx context.Context, role string, args ...string) error {
	return podman.Mutate(ctx, o.engine, o.out, o.diagnostic, role, args...)
}

// Launch and rollback choose *whether* to change resources. Keep each
// Podman command and its matrix fault point together here.

type Network struct{ Name, Label string }
type Tag struct{ ID, Name string }

func (o operations) CreatePlainNetwork(ctx context.Context, n Network) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.mutate(ctx, "plain-network", "network", "create", "--label", n.Label, n.Name)
}

func (o operations) CreateExternalNetwork(ctx context.Context, n Network) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.mutate(ctx, "external-network", "network", "create", "--label", n.Label, n.Name)
}

func (o operations) StartProxy(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.mutate(ctx, "proxy-start", "start", name)
}

func (o operations) StartDevelopment(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.mutate(ctx, "development-start", "start", name)
}

func (o operations) RestoreTag(ctx context.Context, tag Tag) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.mutate(ctx, "rollback", "image", "tag", tag.ID, tag.Name)
}

func (o operations) RemoveTag(ctx context.Context, tag Tag) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.mutate(ctx, "rollback", "image", "untag", tag.ID, tag.Name)
}

func (o operations) RollbackRemove(ctx context.Context, t inventory.Target) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch t.Kind {
	case "container":
		return o.mutate(ctx, "rollback", "rm", "-f", t.Name)
	case "network", "volume":
		return o.mutate(ctx, "rollback", t.Kind, "rm", t.Name)
	}
	return invalid
}

type Operations = operations

func New(engine podman.Mutable, execute func(*exec.Cmd) error, out io.Writer) Operations {
	return operations{engine, execute, out, os.Stderr, pause}
}

var invalid = errors.New("invalid resource operation arguments")

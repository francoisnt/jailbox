// Package resources implements individual operations. Lifecycle commands own
// ordering, attempts, and rollback of published resources.
package resources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/host/core/internal/podman"
)

type operations struct {
	engine          podman.Mutable
	execute         func(*exec.Cmd) error
	out, diagnostic io.Writer
	pause           func(context.Context) error
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(time.Second):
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
func (o operations) change(ctx context.Context, op string, a []string) error {
	switch {
	case op == "create-plain-network" && len(a) == 2:
		return o.mutate(ctx, "plain-network", "network", "create", "--label", a[1], a[0])
	case op == "create-external-network" && len(a) == 2:
		return o.mutate(ctx, "external-network", "network", "create", "--label", a[1], a[0])
	case op == "start-proxy" && len(a) == 1:
		return o.mutate(ctx, "proxy-start", "start", a[0])
	case op == "start-development" && len(a) == 1:
		return o.mutate(ctx, "development-start", "start", a[0])
	case op == "restore-tag" && len(a) == 2:
		return o.mutate(ctx, "rollback", "image", "tag", a[0], a[1])
	case op == "remove-tag" && len(a) == 2:
		return o.mutate(ctx, "rollback", "image", "untag", a[0], a[1])
	case op == "rollback-remove" && len(a) == 2:
		switch a[0] {
		case "container":
			return o.mutate(ctx, "rollback", "rm", "-f", a[1])
		case "network", "volume":
			return o.mutate(ctx, "rollback", a[0], "rm", a[1])
		}
	}
	return invalid
}

type Operations = operations

func New(engine podman.Mutable, execute func(*exec.Cmd) error, out io.Writer) Operations {
	return operations{engine, execute, out, os.Stderr, pause}
}

func (o operations) Query(ctx context.Context, release, op string, a ...string) (string, error) {
	var out strings.Builder
	o.out = &out
	err := o.Do(ctx, release, op, a...)
	return strings.TrimSuffix(out.String(), "\n"), err
}
func (o operations) Do(ctx context.Context, release, op string, a ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	switch op {
	case "forwarding-state":
		if len(a) == 3 {
			result, err := forwardingState(a[0], a[1], a[2] == "true")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(o.out, result)
			return err
		}
	case "home-check":
		if len(a) == 5 {
			result, err := homeEligibility(a[0], a[1], a[2], a[3], a[4])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(o.out, result)
			return err
		}
	case "home-remove":
		if len(a) == 1 {
			return removeHomeRecord(a[0])
		}
	case "relay-session":
		if len(a) == 3 {
			return o.relaySession(ctx, release, a[0], a[1], a[2])
		}
	case "create-plain-network", "create-external-network", "start-proxy", "start-development", "restore-tag", "remove-tag", "rollback-remove":
		return o.change(ctx, op, a)
	case "state-path", "state-check", "state-create", "ssh-remove", "ssh-absent", "ssh-present":
		if len(a) == 1 {
			return stateOperation(op, a[0])
		}
	case "file":
		if len(a) == 3 {
			return checkFile(a[0], a[1], a[2])
		}
	case "ssh-create", "ssh-validate", "ssh-resume":
		if len(a) == 5 {
			s := credentials{a[0], a[1], a[2], a[3], a[4]}
			if op == "ssh-create" {
				return o.create(ctx, s)
			}
			if err := o.validate(ctx, s, s.root()); err != nil {
				return err
			}
			if op == "ssh-resume" {
				return o.resume(ctx, s)
			}
			return nil
		}
	case "ssh-receipt":
		if len(a) == 1 {
			id, err := receipt(a[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(o.out, id)
			return err
		}
	case "ssh-wait":
		if len(a) == 2 {
			return o.wait(ctx, a[0], a[1])
		}
	case "ssh-instructions":
		if len(a) == 2 {
			return instructions(o.out, a[0], a[1])
		}
	case "downloader":
		if len(a) == 3 {
			return o.downloader(ctx, a[0], a[1], a[2])
		}
	case "session":
		return o.session(ctx, release, a)
	case "mounts":
		if len(a) >= 2 {
			return writeMounts(o.out, a)
		}
	case "run":
		if len(a) >= 15 {
			return o.launch(ctx, a)
		}
	case "image-tag", "image-cache", "image-build", "image-validate", "image-wrapper", "image-user", "image-prepare", "image-probe", "image-proxy":
		return o.image(ctx, release, op, a)
	case "internal-network", "subnet", "proxy-ip", "proxy-run", "proxy-files", "proxy-check", "proxy-ready", "egress":
		return o.network(ctx, release, op, a)
	}
	return invalid
}

var invalid = errors.New("invalid resource operation arguments")

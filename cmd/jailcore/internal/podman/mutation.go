package podman

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
)

type Mutable interface {
	Engine
	Stream(context.Context, io.Writer, io.Writer, ...string) error
}

// Podman receives terminal signals directly. Check cancellation before
// starting a change, then wait for Podman to finish its own cleanup.
func (CLI) Stream(ctx context.Context, out, diagnostic io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fault.Stream(args); err != nil {
		return err
	}
	cmd := exec.Command("podman", args...)
	cmd.Stdout, cmd.Stderr = out, diagnostic
	return cmd.Run()
}

func Mutate(ctx context.Context, engine Mutable, out, diagnostic io.Writer, role string, args ...string) error {
	return fault.Do(role, func() error {
		if err := engine.Stream(ctx, out, diagnostic, args...); err != nil {
			return fmt.Errorf("podman %s: %w", args[0], err)
		}
		return nil
	})
}

func Exists(ctx context.Context, engine Engine, kind, name string) (bool, error) {
	_, err := engine.Output(ctx, kind, "exists", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && ctx.Err() == nil {
		return false, nil
	}
	return err == nil, err
}

package relayconfig

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"testing"

	"github.com/francoisnt/jailbox/internal/processexit/exittest"
)

func TestSessionGroup(t *testing.T) {
	exittest.Group(t, func(ctx context.Context, dir string) error {
		_, err := observe(ctx, dir, nil, io.Discard)
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 7 {
			return nil
		}
		return err
	})
}

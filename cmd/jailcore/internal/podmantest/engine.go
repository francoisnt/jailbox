// Package podmantest supplies a programmable in-process Podman CLI for core tests.
package podmantest

import (
	"context"
	"io"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

type Engine struct {
	Run func(...string) ([]byte, error)
}

func (e Engine) Output(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return e.Run(args...)
}

func (e Engine) Stream(ctx context.Context, out, diagnostic io.Writer, args ...string) error {
	data, err := e.Output(ctx, args...)
	podman.WriteDiagnostics(diagnostic, err)
	if out != nil && len(data) > 0 {
		if _, writeErr := out.Write(data); err == nil {
			return writeErr
		}
	}
	return err
}

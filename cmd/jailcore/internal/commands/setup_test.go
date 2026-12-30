package commands

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/francoisnt/jailbox/internal/processexit/exittest"
)

func TestProviderGroup(t *testing.T) {
	exittest.Group(t, func(ctx context.Context, dir string) error {
		l := launch{
			sandbox: &sandbox{machine: &machine{ctx: ctx, paths: runtimePaths{dir: dir}, project: dir}},
			home:    homeSetup{provider: filepath.Join(dir, "git")},
		}
		in, err := l.provide()
		if in != nil {
			in.Close()
		}
		if ctx.Err() != nil {
			var f failure
			if !errors.As(err, &f) || f.code != 137 || err.Error() != "SETUP_INPUT_SCRIPT failed (exit 137)." {
				t.Errorf("interrupted provider lost its exit status: %v", err)
			}
		}
		return err
	})
}

package commands

import (
	"errors"
	"fmt"
	"os"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/configuration"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"golang.org/x/sys/unix"
)

const mismatch = "cannot verify that this is the project directory the sandbox was created for. Restore the original checkout, run 'jailbox' in a terminal or start fresh with 'jailcore --clean' (deletes unpublished work)"

func (m *machine) boundary() error {
	return configuration.Boundary(m.project, os.Getenv("HOME"), m.paths.root)
}

// A project can have only a retained volume, or only files left by an
// interrupted operation. Check Podman only when the files cannot decide.
func (m *machine) identity(hasResources func() (bool, error)) (projectidentity.Check, bool, error) {
	if err := resources.CheckPath(m.ctx, m.paths.dir); err != nil {
		return projectidentity.Check{}, false, err
	}
	c, err := projectidentity.Inspect(m.paths.dir, m.project)
	if err != nil || !c.Missing {
		return c, c.Changed, err
	}
	files, err := os.ReadDir(m.paths.dir)
	if err != nil && !os.IsNotExist(err) {
		return c, false, err
	}
	if len(files) > 0 {
		return c, true, nil
	}
	filled, err := resources.PortalHasFiles(m.paths.portal)
	if err != nil || filled {
		return c, filled, err
	}
	exists, err := hasResources()
	return c, exists, err
}

// project-check is the frontend handshake. Core never reads the answer.
// Recheck the directory token after the user has answered.
func projectCheck(m *machine, args []string) error {
	if len(args) > 1 {
		return failure{2, errors.New("usage: jailcore project-check [TOKEN]")}
	}
	if err := m.boundary(); err != nil {
		return err
	}
	c, confirm, err := m.identity(func() (bool, error) {
		if err := require("podman"); err != nil {
			return false, err
		}
		found, err := m.inventory().Present(m.targets())
		return len(found) > 0, err
	})
	if err != nil {
		return err
	}
	if confirm {
		_, inputErr := unix.IoctlGetWinsize(0, unix.TIOCGWINSZ)
		_, promptErr := unix.IoctlGetWinsize(2, unix.TIOCGWINSZ)
		if inputErr != nil || promptErr != nil {
			return errors.New("Cannot verify the original project directory. Run 'jailbox' in a terminal, put the original checkout back or start fresh with 'jailbox --clean' (deletes unpublished work)")
		}
	}
	if len(args) == 1 {
		if !confirm || args[0] != c.Token() {
			return errors.New(mismatch)
		}
		if err := resources.CreateState(m.ctx, m.paths.dir); err != nil {
			return err
		}
		return c.Store(m.ctx, m.paths.dir, m.project, true)
	}
	status := "ok"
	if confirm {
		status = "confirm"
	} else if c.Pending {
		status = "pending"
	}
	_, err = fmt.Println(status, c.Token())
	return err
}

func (s *sandbox) checkProject() error {
	c, confirm, err := s.identity(func() (bool, error) {
		for _, rows := range []map[string]podman.Observation{s.snapshot.Containers, s.snapshot.Networks, s.snapshot.Volumes} {
			for _, row := range rows {
				if row.Data != nil {
					return true, nil
				}
			}
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	if confirm {
		return errors.New(mismatch)
	}
	s.identityCheck = c
	return nil
}

func (s *sandbox) recheckProject() error {
	current, err := projectidentity.Inspect(s.paths.dir, s.project)
	if err != nil {
		return err
	}
	if current != s.identityCheck {
		return errors.New(mismatch)
	}
	return s.ctx.Err()
}

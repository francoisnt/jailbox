// Package projectidentity guards reuse of state keyed by a physical path.
package projectidentity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
)

const File = "project-identity"
const recovery = "Check the project identity record and its permissions. Restore a valid record or save your work before 'jailbox --clean', which deletes unpublished work."

type stamp struct {
	inode          uint64
	seconds, nanos int64
}

func (s stamp) String() string {
	return fmt.Sprintf("%d:%d:%d", s.inode, s.seconds, s.nanos)
}

// Pending permits attachment for recovery. Only a completed launch can
// authorize Git again, even if the user accepted the very same directory.
type Check struct {
	current                   stamp
	Missing, Changed, Pending bool
}

func (c Check) Token() string { return c.current.String() }

// DirectoryToken also identifies the host folder mounted by a container.
func DirectoryToken(path string) (string, error) {
	s, err := directory(path)
	if err != nil {
		return "", err
	}
	if s.inode == 0 {
		return "", errors.New("directory has no usable file number")
	}
	return s.String(), nil
}

func Inspect(dir, project string) (Check, error) {
	current, err := directory(project)
	if err != nil {
		return Check{}, fmt.Errorf("cannot identify project directory: %w. Restore the checkout and run 'jailbox' first", err)
	}
	if current.inode == 0 {
		return Check{}, errors.New("project directory has no usable file number")
	}
	return inspect(dir, current)
}

func inspect(dir string, current stamp) (Check, error) {
	c := Check{current: current}
	data, err := privatefile.Read(filepath.Join(dir, File), 128)
	if err != nil {
		return Check{}, fmt.Errorf("%w. %s", err, recovery)
	}
	if data == nil {
		c.Missing = true
		return c, nil
	}
	var saved stamp
	var state string
	if _, err := fmt.Sscanf(string(data), "%s %d:%d:%d", &state, &saved.inode, &saved.seconds, &saved.nanos); err != nil ||
		(state != "ready" && state != "pending") || saved.inode == 0 || saved.nanos < 0 || saved.nanos >= 1e9 || string(data) != state+" "+saved.String()+"\n" {
		return Check{}, errors.New("malformed project identity record. " + recovery)
	}
	c.Changed = saved != current
	c.Pending = state == "pending"
	return c, nil
}

func (c Check) Store(ctx context.Context, dir, project string, pending bool) error {
	state := "ready"
	if pending {
		state = "pending"
	}
	return privatefile.WriteWithRename(dir, File, []byte(state+" "+c.Token()+"\n"), 0600, func(from, to string) error {
		now, err := Inspect(dir, project)
		if err != nil {
			return err
		}
		if now != c {
			return errors.New("project changed during operation. Run 'jailbox' again")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Rename(from, to)
	})
}

func RequireGit(dir, project string) error {
	c, err := Inspect(dir, project)
	if err != nil {
		return fmt.Errorf("%w Then run 'jailbox' first", err)
	}
	if c.Missing || c.Changed || c.Pending {
		return errors.New("Git access requires a successful launch for this project directory. Run 'jailbox' first")
	}
	return nil
}

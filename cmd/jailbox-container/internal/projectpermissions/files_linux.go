package projectpermissions

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/unix"
)

type worktree int

func openTree(project string) (worktree, error) {
	fd, err := unix.Open(project, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	return worktree(fd), err
}

func (tree worktree) close() { unix.Close(int(tree)) }

func skipped(err error) bool {
	// Git can list a staged removal or a path replaced by a symlink or a
	// different file type. None of those paths needs a permission change.
	return errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP)
}

func (tree worktree) setWritable(path string, writable bool) error {
	parent := int(tree)
	defer func() {
		if parent != int(tree) {
			unix.Close(parent)
		}
	}()
	for {
		dir, rest, nested := strings.Cut(path, "/")
		if !nested {
			break
		}
		fd, err := unix.Openat(parent, dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if skipped(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if parent != int(tree) {
			unix.Close(parent)
		}
		parent, path = fd, rest
	}
	fd, err := unix.Openat(parent, path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if skipped(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFREG || (info.Mode&0200 != 0) == writable {
		return nil
	}
	mode := info.Mode & 07777
	if writable {
		mode |= 0200
	} else {
		mode &^= 0200
	}
	// chmod the open inode, including files with mode 0000. The procfs
	// descriptor path also works on kernels without fchmodat2.
	return unix.Chmod(fmt.Sprintf("/proc/self/fd/%d", fd), mode)
}

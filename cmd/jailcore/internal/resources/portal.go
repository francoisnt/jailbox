package resources

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"golang.org/x/sys/unix"
)

// The sandbox owns the mount root and can change its mode. Keep its
// parent private and outside every mount, including during cleanup.
func portalParent(path string, create bool) error {
	parent, _ := filepath.Split(path)
	parent = strings.TrimSuffix(parent, "/")
	if err := statePath(parent); err != nil {
		return err
	}
	if create {
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
	}
	info, err := os.Lstat(parent)
	if !create && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !safeMetadata(info, 0700, true) {
		return fmt.Errorf("portal parent %q must belong to the current user with mode 700", parent)
	}
	return nil
}

func PortalExists(path string) (bool, error) {
	if err := portalParent(path, false); err != nil {
		return false, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

func PortalHasFiles(path string) (bool, error) {
	exists, err := PortalExists(path)
	if err != nil || !exists {
		return false, err
	}
	filled, err := hostinputs.HasEntries(path)
	// Treat an unreadable portal as saved work when checking or retiring identity.
	if errors.Is(err, os.ErrPermission) {
		return true, nil
	}
	return filled, err
}

func CreatePortal(path string) (bool, error) {
	if err := portalParent(path, true); err != nil {
		return false, err
	}
	err := os.Mkdir(path, 0700)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	return err == nil, err
}

func PortalToken(path string) (string, error) {
	if err := portalParent(path, false); err != nil {
		return "", err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("cannot inspect portal %q: %w", path, err)
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("portal %q is unsafe. Use a real directory owned by the current user", path)
	}
	return projectidentity.DirectoryToken(path)
}

func RemoveEmptyPortal(path string) error {
	if err := portalParent(path, false); err != nil {
		return err
	}
	return os.NewSyscallError("remove empty portal "+path, unix.Rmdir(path))
}

func RemovePortal(path string) error {
	if err := portalParent(path, false); err != nil {
		return err
	}
	if err := os.RemoveAll(path); !errors.Is(err, os.ErrPermission) {
		return err
	}
	// Only full cleanup, after container removal, can repair permissions.
	if err := repairPortalDirs(unix.AT_FDCWD, path); err != nil {
		return fmt.Errorf("cannot restore directory access for portal cleanup at %q: %w", path, err)
	}
	return os.RemoveAll(path)
}

// Work relative to open directories. Never chmod files (including hard
// links) or follow links, even in a subtree that was unreadable on launch.
func repairPortalDirs(parent int, name string) error {
	var info unix.Stat_t
	if err := unix.Fstatat(parent, name, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil
	}
	if info.Mode&0700 != 0700 {
		if err := allowPortalCleanup(parent, name); err != nil {
			return err
		}
	}
	fd, err := unix.Openat(parent, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), name)
	defer dir.Close()
	for {
		names, err := dir.Readdirnames(128)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		for _, child := range names {
			if err := repairPortalDirs(fd, child); err != nil {
				return err
			}
		}
	}
}

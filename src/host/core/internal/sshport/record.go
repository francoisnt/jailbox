package sshport

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	recordName = "ssh-port"
	recordMode = 0600
	dirFlags   = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
)

var projectHash = regexp.MustCompile(`^[0-9a-f]{12}$`)

// Walk every component without following links. Keep the directory open for
// subsequent operations so path replacement cannot redirect reads or renames.
func openStateParent(path string) (*os.File, error) {
	fd, err := unix.Open("/", dirFlags|searchDirectory, 0)
	if err != nil {
		return nil, err
	}
	for _, component := range strings.Split(path, "/") {
		if component == "" {
			continue
		}
		child, err := unix.Openat(fd, component, dirFlags|searchDirectory, 0)
		unix.Close(fd)
		if err != nil {
			return nil, err
		}
		fd = child
	}
	// Only the projects directory needs to be opened for enumeration.
	parent, err := unix.Openat(fd, ".", dirFlags, 0)
	unix.Close(fd)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(parent), path), nil
}

func splitProjectDir(path string) (string, string, error) {
	parent, name := filepath.Split(path)
	if !filepath.IsAbs(path) || !projectHash.MatchString(name) {
		return "", "", errors.New("invalid SSH port record path")
	}
	return parent, name, nil
}

func openProjectDir(parent *os.File, name string) (*os.File, error) {
	fd, err := unix.Openat(int(parent.Fd()), name, dirFlags, 0)
	if err != nil {
		return nil, err
	}
	var info unix.Stat_t
	if err = unix.Fstat(fd, &info); err == nil && !owned(info) {
		err = errors.New("directory is not privately writable by the invoking user")
	}
	if err != nil {
		unix.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), name), nil
}

func owned(info unix.Stat_t) bool {
	return info.Uid == uint32(os.Geteuid()) && info.Mode&022 == 0
}

func safeRecord(info unix.Stat_t) bool {
	return info.Mode&unix.S_IFMT == unix.S_IFREG && owned(info) && info.Nlink == 1 && info.Mode&0400 != 0
}

func readRecord(dir *os.File) (int, error) {
	var info unix.Stat_t
	parent := int(dir.Fd())
	if err := unix.Fstatat(parent, recordName, &info, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return 0, err
	}
	if !safeRecord(info) {
		return 0, errors.New("expected a readable, owned regular file with safe permissions")
	}
	fd, err := unix.Openat(parent, recordName, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, err
	}
	file := os.NewFile(uintptr(fd), recordName)
	defer file.Close()
	if err = unix.Fstat(fd, &info); err != nil {
		return 0, err
	}
	if !safeRecord(info) {
		return 0, errors.New("SSH port record changed during inspection")
	}
	const limit = len("65535\n")
	data, err := io.ReadAll(io.LimitReader(file, int64(limit+1)))
	if err != nil {
		return 0, err
	}
	if len(data) > limit {
		return 0, errors.New("SSH port record is oversized")
	}
	return Parse(strings.TrimSuffix(string(data), "\n"))
}

func readProjectRecord(parent *os.File, name string) (int, error) {
	dir, err := openProjectDir(parent, name)
	if err != nil {
		return 0, err
	}
	defer dir.Close()
	return readRecord(dir)
}

func warnUnreadable(out io.Writer, path string, err error) {
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(out, "Warning: ignoring SSH port record %q: %v\n", path, err)
	}
}

func readRecords(projectDir string, reserved map[int]bool, diagnostics io.Writer) (int, error) {
	path, current, err := splitProjectDir(projectDir)
	if err != nil {
		return 0, err
	}
	parent, err := openStateParent(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("could not open SSH port state directory %q: %w", path, err)
	}
	defer parent.Close()
	dir, err := openProjectDir(parent, current)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("unsafe SSH port state directory %q: %w", projectDir, err)
	}
	var stored int
	if dir != nil {
		defer dir.Close()
		stored, err = readRecord(dir)
		warnUnreadable(diagnostics, filepath.Join(projectDir, recordName), err)
	}
	names, err := parent.Readdirnames(-1)
	if err != nil {
		return 0, fmt.Errorf("could not list SSH port records: %w", err)
	}
	for _, name := range names {
		if name == current || !projectHash.MatchString(name) {
			continue
		}
		port, err := readProjectRecord(parent, name)
		warnUnreadable(diagnostics, filepath.Join(path, name, recordName), err)
		if port != 0 {
			reserved[port] = true
		}
	}
	return stored, nil
}

func storeRecord(ctx context.Context, projectDir string, port int, diagnostics io.Writer) error {
	path, name, err := splitProjectDir(projectDir)
	if err != nil {
		return err
	}
	parent, err := openStateParent(path)
	if err != nil {
		return err
	}
	defer parent.Close()
	dir, err := openProjectDir(parent, name)
	if err != nil {
		return err
	}
	defer dir.Close()

	current, err := readRecord(dir)
	if current == port {
		return nil
	}
	warnUnreadable(diagnostics, filepath.Join(projectDir, recordName), err)

	stateFD := int(dir.Fd())
	temp := ".ssh-port." + rand.Text()
	fd, err := unix.Openat(stateFD, temp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC, recordMode)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(stateFD, temp, 0)
	file := os.NewFile(uintptr(fd), temp)
	writeErr := file.Chmod(recordMode)
	if writeErr == nil {
		_, writeErr = fmt.Fprintln(file, port)
	}
	if err := errors.Join(writeErr, file.Close(), ctx.Err()); err != nil {
		return err
	}
	return unix.Renameat(stateFD, temp, stateFD, recordName)
}

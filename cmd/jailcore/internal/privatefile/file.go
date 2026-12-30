// Package privatefile reads bounded private records and publishes files atomically.
package privatefile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Read reads a small regular file that only this user can access.
// A missing file returns nil data and no error.
func Read(path string, limit int64) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err == unix.ENOENT {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not open %s", filepath.Base(path))
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG ||
		info.Mode&0077 != 0 || info.Uid != uint32(os.Getuid()) {
		return nil, fmt.Errorf("unsafe %s", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("could not read %s", filepath.Base(path))
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

// Write publishes complete contents atomically.
func Write(directory, name string, data []byte, mode os.FileMode) error {
	return WriteWithRename(directory, name, data, mode, os.Rename)
}

// WriteWithRename lets the caller guard the final rename after closing the temporary file.
func WriteWithRename(directory, name string, data []byte, mode os.FileMode, rename func(string, string) error) (err error) {
	file, err := os.CreateTemp(directory, "."+name+"-")
	if err != nil {
		return fmt.Errorf("could not prepare %s: %w", name, err)
	}
	temporary := file.Name()
	defer func() {
		if cleanupErr := os.Remove(temporary); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
			err = errors.Join(err, fmt.Errorf("could not clean up %s: %w", name, cleanupErr))
		}
	}()
	_, writeErr := file.Write(data)
	chmodErr := file.Chmod(mode)
	closeErr := file.Close()
	if err := errors.Join(writeErr, chmodErr, closeErr); err != nil {
		return err
	}
	if err := rename(temporary, filepath.Join(directory, name)); err != nil {
		return fmt.Errorf("could not publish %s: %w", name, err)
	}
	return nil
}

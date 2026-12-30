package sshport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
)

const recordName = "ssh-port"

var projectHash = regexp.MustCompile(`^[0-9a-f]{12}$`)

// Launch checks the shared ancestors. Check each project's own directory
// before reading a port, including projects other than the one being launched.
func checkProjectDir(dir string) error {
	_, name := filepath.Split(dir)
	if !filepath.IsAbs(dir) || !projectHash.MatchString(name) {
		return errors.New("invalid SSH port record path")
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || info.Mode()&022 != 0 {
		return errors.New("expected a real directory owned by the invoking user and not writable by others")
	}
	return nil
}

func readRecord(dir string, diagnostics io.Writer) int {
	path := filepath.Join(dir, recordName)
	data, err := privatefile.Read(path, int64(len("65535\n")))
	var port int
	if err == nil && data != nil {
		port, err = Parse(strings.TrimSuffix(string(data), "\n"))
	}
	if err != nil {
		fmt.Fprintf(diagnostics, "Warning: ignoring SSH port record %q: %v\n", path, err)
	}
	return port
}

func readRecords(projectDir string, reserved map[int]bool, diagnostics io.Writer) (int, error) {
	parent, current := filepath.Dir(projectDir), filepath.Base(projectDir)
	info, err := os.Lstat(parent)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, fmt.Errorf("unsafe SSH port state directory %q", parent)
	}
	var stored int
	if err := checkProjectDir(projectDir); err == nil {
		stored = readRecord(projectDir, diagnostics)
	} else if !errors.Is(err, os.ErrNotExist) {
		return 0, fmt.Errorf("unsafe SSH port state directory %q: %w", projectDir, err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return 0, fmt.Errorf("could not list SSH port records: %w", err)
	}
	for _, entry := range entries {
		if entry.Name() == current || !projectHash.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(parent, entry.Name())
		if err := checkProjectDir(dir); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				fmt.Fprintf(diagnostics, "Warning: ignoring SSH port record in %q: %v\n", dir, err)
			}
			continue
		}
		if port := readRecord(dir, diagnostics); port != 0 {
			reserved[port] = true
		}
	}
	return stored, nil
}

func storeRecord(ctx context.Context, projectDir string, port int, diagnostics io.Writer) error {
	if err := checkProjectDir(projectDir); err != nil {
		return err
	}
	if readRecord(projectDir, diagnostics) == port {
		return nil
	}
	return privatefile.WriteWithRename(projectDir, recordName, []byte(fmt.Sprintln(port)), 0600, func(from, to string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return os.Rename(from, to)
	})
}

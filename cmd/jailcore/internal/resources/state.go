package resources

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
)

var control = regexp.MustCompile("[\\x00-\\x1f\\x7f]")

// Never clean away an ancestor followed by .. before checking it for links.
func statePath(dir string) error {
	fail := func(path, reason string) error {
		return fmt.Errorf("SSH state path '%s' %s; jailbox will not read or remove credentials through it.\nReplace that path with a real directory, or point XDG_STATE_HOME at one. Repeat your original launch with the intended settings, including any --config selection. Machine callers use 'jailcore up' only with the matching machine environment.", path, reason)
	}
	if control.MatchString(dir) {
		return fail(dir, "contains an ASCII control character")
	}
	if !filepath.IsAbs(dir) || dir == "/" {
		return fail(dir, "is not an absolute project directory")
	}
	path := ""
	for part := range strings.SplitSeq(dir, "/") {
		if part == "" {
			continue
		}
		path += "/" + part
		info, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fail(path, "is inaccessible")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fail(path, "is a symlink")
		}
		if !info.IsDir() {
			return fail(path, "is not a directory")
		}
	}
	return nil
}

func safeFile(path string, mode os.FileMode, dir bool) bool {
	info, err := os.Lstat(path)
	return err == nil && safeMetadata(info, mode, dir)
}

func safeMetadata(info os.FileInfo, mode os.FileMode, dir bool) bool {
	if info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return false
	}
	if dir {
		return info.Mode() == os.ModeDir|mode
	}
	return info.Mode() == mode && info.Size() > 0
}

func runtimeDir(path string, create bool) error {
	if err := statePath(path); err != nil {
		return err
	}
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		if !create {
			return nil
		}
		if err := fault.Do("state-directories", func() error { return os.MkdirAll(path, 0700) }); err != nil {
			return err
		}
	}
	if !safeFile(path, 0700, true) {
		return fmt.Errorf("runtime directory '%s' must be owned by UID %d with mode 700; correct its metadata before retrying up", path, os.Geteuid())
	}
	for _, name := range []string{"tinyproxy-filter", "tinyproxy.conf"} {
		file := path + "/" + name
		info, err := os.Lstat(file)
		if !errors.Is(err, os.ErrNotExist) && (err != nil || !info.Mode().IsRegular()) {
			return fmt.Errorf("unsafe runtime file '%s'; replace it with a regular file or remove it before retrying up (stop preserves unrelated runtime files)", file)
		}
	}
	return nil
}

// Enumerate instead of globbing. State paths can contain glob syntax and an
// unreadable directory must not be mistaken for an empty one.
func generations(dir string) ([]string, error) {
	if err := statePath(dir); err != nil {
		return nil, err
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range files {
		switch f.Name() {
		case "ssh-generation", "key", "key.pub", "known_hosts", "known_hosts.old", "ssh_config", "sshd-runtime":
		default:
			if !strings.HasPrefix(f.Name(), ".ssh-generation.") {
				continue
			}
		}
		names = append(names, dir+"/"+f.Name())
	}
	return names, nil
}

func CheckPath(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return statePath(dir)
}

func CheckState(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return runtimeDir(dir, false)
}

func CreateState(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return runtimeDir(dir, true)
}

func RequireNoSSH(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	exists, err := SSHExists(dir)
	if exists {
		return errors.New("SSH generation is orphaned; refusing to overwrite existing material.")
	}
	return err
}

func RemoveSSH(ctx context.Context, dir string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	paths, err := generations(dir)
	if err != nil {
		return err
	}
	return fault.Do("ssh-removal", func() error {
		var result error
		for _, path := range paths {
			result = errors.Join(result, os.RemoveAll(path))
		}
		return result
	})
}

func SSHExists(dir string) (bool, error) { paths, err := generations(dir); return len(paths) > 0, err }

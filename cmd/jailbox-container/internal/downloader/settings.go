// Package downloader owns only delimited proxy settings in the sandbox home.
package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

const (
	begin = "# >>> jailbox managed proxy >>>"
	end   = "# <<< jailbox managed proxy <<<"
)

type update struct {
	path     string
	original os.FileInfo
	data     string
	change   bool
}

func inspect(path, content string, enable bool) (update, error) {
	u := update{path: path}
	unsafe := fmt.Errorf("Unsafe downloader file or malformed managed block: %s", path)
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		if enable {
			u.change = true
			u.data = begin + "\n" + content + "\n" + end + "\n"
		}
		return u, nil
	}
	if err != nil {
		return u, unsafe
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return u, unsafe
	}
	u.original = info
	data, err := io.ReadAll(f)
	if err != nil {
		return u, err
	}
	var user, managed strings.Builder
	inside, count := false, 0
	for line := range strings.SplitAfterSeq(string(data), "\n") {
		switch strings.TrimSuffix(line, "\n") {
		case begin:
			if inside {
				return u, unsafe
			}
			inside = true
			count++
		case end:
			if !inside {
				return u, unsafe
			}
			inside = false
		default:
			if inside {
				managed.WriteString(line)
			} else {
				user.WriteString(line)
			}
		}
	}
	if inside {
		return u, unsafe
	}
	if enable && count == 1 && strings.TrimRight(managed.String(), "\n") == content || !enable && count == 0 {
		return u, nil
	}
	u.change = true
	u.data = user.String()
	if enable {
		if u.data != "" {
			u.data += "\n"
		}
		u.data += begin + "\n" + content + "\n" + end + "\n"
	}
	return u, nil
}

func (u update) unchanged() bool {
	info, err := os.Lstat(u.path)
	if u.original == nil {
		return os.IsNotExist(err)
	}
	return err == nil && os.SameFile(info, u.original) && info.Mode() == u.original.Mode() && info.Size() == u.original.Size() && info.ModTime() == u.original.ModTime() && info.Sys().(*syscall.Stat_t).Nlink == 1
}

func (u update) publish(rename func(string, string) error) (result error) {
	if u.data == "" {
		if !u.unchanged() {
			return errors.New("downloader settings changed during update")
		}
		return os.Remove(u.path)
	}
	f, err := os.CreateTemp(filepath.Dir(u.path), ".jailbox-proxy.*")
	if err != nil {
		return err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, os.Remove(f.Name()))
		}
	}()
	mode := os.FileMode(0600)
	if u.original != nil {
		mode = u.original.Mode()
	}
	if _, err = f.WriteString(u.data); err == nil {
		err = f.Chmod(mode)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if !u.unchanged() {
		return errors.New("downloader settings changed during update")
	}
	return rename(f.Name(), u.path)
}

var ErrStale = errors.New("managed downloader settings are not synchronized")

// Validate both files before updating either. A retry skips a completed
// replacement if a previous attempt stopped between the two renames.
func Sync(args []string, check bool) error {
	return syncFiles(args, check, os.Rename)
}

func syncFiles(args []string, check bool, rename func(string, string) error) error {
	home := os.Getenv("HOME")
	if home == "" {
		return errors.New("missing sandbox home")
	}
	url := ""
	if len(args) == 2 && args[0] == "enable" && args[1] != "" && !strings.ContainsAny(args[1], "\r\n") {
		url = args[1]
	} else if len(args) != 1 || args[0] != "disable" {
		return errors.New("invalid downloader arguments")
	}
	curl, err := inspect(filepath.Join(home, ".curlrc"), "proxy = \""+url+"\"", url != "")
	if err != nil {
		return err
	}
	wget, err := inspect(filepath.Join(home, ".wgetrc"), "use_proxy = on\nhttp_proxy = "+url+"\nhttps_proxy = "+url, url != "")
	if err != nil {
		return err
	}
	if !curl.change && !wget.change {
		return nil
	}
	if check {
		return ErrStale
	}
	// An ordinary termination signal must not strand a staged file. Finish
	// the current atomic replacement before reporting interruption.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	for _, u := range []update{curl, wget} {
		if !u.change {
			continue
		}
		if err := u.publish(rename); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
}

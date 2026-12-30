package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

const lockWaitNotice = 3 * time.Second

// CacheLock takes an operation-wide lock. Incoming and served share the
// review lock; distinct mirrors do not serialize each other's transfers.
// The descriptor is never inherited by child Git or credential processes.
// Closing the returned file releases the lock. onWait reports the initial
// wait and subsequent changes in shutdown status, outside the Git stream.
func (state StateLayout) CacheLock(ctx context.Context, kind CacheKind, remote string, onWait func(string)) (*os.File, error) {
	cache, err := state.CachePath(kind, remote)
	if err != nil {
		return nil, err
	}
	path := cache + ".lock"
	if kind != MirrorCache {
		path = filepath.Join(state.root, "review.lock")
	}
	return acquireLock(ctx, path, unix.LOCK_EX, onWait, readShutdownStatus)
}

// BeginTransfer holds a shared lifecycle admission lock. The forwarding
// worker passes it only to its lock-owning supervisor, never to Git. That
// keeps retirement able to wait for a supervisor even if the worker dies.
func BeginTransfer(ctx context.Context, relayDir string) (*os.File, error) {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return nil, err
	}
	return acquireLock(ctx, filepath.Join(state.root, "transfers.lock"), unix.LOCK_SH, nil, nil)
}

func (state StateLayout) quiesce(ctx context.Context, diagnostics io.Writer) (*os.File, error) {
	return acquireLock(ctx, filepath.Join(state.root, "transfers.lock"), unix.LOCK_EX, func(message string) {
		if message == "" {
			message = "jailbox: waiting for active Git relay operations to finish"
		}
		fmt.Fprintln(diagnostics, message)
	}, func(*os.File) (string, error) {
		return state.transferShutdownStatus(unix.Flock)
	})
}

// Quiesce waits for all admitted transfers and their supervisors to leave.
func Quiesce(ctx context.Context, relayDir string, diagnostics io.Writer) error {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return err
	}
	lock, err := state.quiesce(ctx, diagnostics)
	if err != nil {
		return err
	}
	return lock.Close()
}

func openPrivateLock(path string, create bool) (*os.File, error) {
	flags := unix.O_RDWR | unix.O_NOFOLLOW | unix.O_CLOEXEC
	if create {
		flags |= unix.O_CREAT
	}
	fd, err := unix.Open(path, flags, 0600)
	if err != nil {
		return nil, errors.New("could not open Git relay cache lock")
	}
	file := os.NewFile(uintptr(fd), path)
	var stat unix.Stat_t
	if err := unix.Fstat(fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFREG ||
		stat.Mode&0077 != 0 || stat.Uid != uint32(os.Getuid()) {
		file.Close()
		return nil, errors.New("unsafe Git relay cache lock")
	}
	return file, nil
}

func acquireLock(ctx context.Context, path string, mode int, onWait func(string), inspect func(*os.File) (string, error)) (*os.File, error) {
	file, err := openPrivateLock(path, true)
	if err != nil {
		return nil, err
	}
	fd := int(file.Fd())
	nextNotice := time.Now().Add(lockWaitNotice)
	var reported bool
	var previous string
	for {
		if err := ctx.Err(); err != nil {
			file.Close()
			return nil, err
		}
		err := unix.Flock(fd, mode|unix.LOCK_NB)
		if err == nil {
			if mode == unix.LOCK_EX {
				// Discard any advisory status left by an interrupted owner.
				_ = file.Truncate(0)
			}
			return file, nil
		}
		if err != unix.EWOULDBLOCK && err != unix.EINTR {
			file.Close()
			return nil, errors.New("could not acquire Git relay cache lock")
		}
		if !time.Now().Before(nextNotice) {
			// Explain the wait before consulting advisory status, which
			// can itself be slow if the state filesystem is unhealthy.
			if !reported && onWait != nil {
				onWait("")
			}
			reported = true
			var message string
			if inspect != nil {
				message, err = inspect(file)
				if err != nil {
					file.Close()
					return nil, err
				}
			}
			if onWait != nil && message != previous {
				onWait(message)
			}
			previous = message
			nextNotice = time.Now().Add(time.Second)
		}
		select {
		case <-ctx.Done():
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func reviewLockNotice(diagnostics io.Writer) func(string) {
	return func(message string) {
		if message == "" {
			message = "jailbox: waiting for an active Git review fetch"
		}
		fmt.Fprintln(diagnostics, message)
	}
}

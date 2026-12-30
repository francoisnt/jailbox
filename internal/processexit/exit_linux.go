//go:build linux

package processexit

import "golang.org/x/sys/unix"

// Wait blocks until the process exits and leaves it unreaped, so its ID
// and the process group ID it leads stay reserved until the caller reaps it.
func Wait(pid int) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if err != unix.EINTR {
			return err
		}
	}
}

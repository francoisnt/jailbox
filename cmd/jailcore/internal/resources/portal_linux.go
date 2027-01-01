package resources

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// Pin the directory even with mode 000. The descriptor path also works
// on Linux kernels without fchmodat2.
func allowPortalCleanup(parent int, name string) error {
	fd, err := unix.Openat(parent, name, unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Chmod(fmt.Sprintf("/proc/self/fd/%d", fd), 0700)
}

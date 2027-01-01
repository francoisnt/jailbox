package resources

import "golang.org/x/sys/unix"

func allowPortalCleanup(parent int, name string) error {
	return unix.Fchmodat(parent, name, 0700, unix.AT_SYMLINK_NOFOLLOW)
}

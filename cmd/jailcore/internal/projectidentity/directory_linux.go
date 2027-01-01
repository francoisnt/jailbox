package projectidentity

import "golang.org/x/sys/unix"

func directory(path string) (stamp, error) {
	var info unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_TYPE|unix.STATX_INO|unix.STATX_BTIME, &info)
	if err == unix.ENOSYS || err == nil && info.Mask&unix.STATX_INO == 0 {
		var basic unix.Stat_t
		if err := unix.Lstat(path, &basic); err != nil {
			return stamp{}, err
		}
		if basic.Mode&unix.S_IFMT != unix.S_IFDIR {
			return stamp{}, unix.ENOTDIR
		}
		return stamp{inode: basic.Ino}, nil
	}
	if err != nil {
		return stamp{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return stamp{}, unix.ENOTDIR
	}
	s := stamp{inode: info.Ino}
	if info.Mask&unix.STATX_BTIME != 0 {
		s.seconds, s.nanos = info.Btime.Sec, int64(info.Btime.Nsec)
	}
	return s, nil
}

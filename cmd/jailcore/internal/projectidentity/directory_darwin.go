package projectidentity

import "golang.org/x/sys/unix"

func directory(path string) (stamp, error) {
	var info unix.Stat_t
	if err := unix.Lstat(path, &info); err != nil {
		return stamp{}, err
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR {
		return stamp{}, unix.ENOTDIR
	}
	return stamp{info.Ino, info.Btim.Sec, info.Btim.Nsec}, nil
}

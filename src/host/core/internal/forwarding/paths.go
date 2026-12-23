package forwarding

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC

type identity [2]uint64

func fileID(info *unix.Stat_t) identity {
	return identity{uint64(info.Dev), uint64(info.Ino)}
}

func directoryID(fd int) (identity, error) {
	var info unix.Stat_t
	err := unix.Fstat(fd, &info)
	return fileID(&info), err
}

func inTree(path, root string) bool {
	path, root = filepath.Clean(path), filepath.Clean(root)
	return path == root || strings.HasPrefix(path, strings.TrimSuffix(root, "/")+"/")
}

func locateSSH(project string) (string, error) {
	const name = "ssh"
	path, err := exec.LookPath(name)
	if err != nil || !filepath.IsAbs(path) {
		return "", fmt.Errorf("host executable %s is unavailable on an absolute PATH entry", name)
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("host executable %s is unavailable: %w", name, err)
	}
	if inTree(path, project) || inTree(resolved, project) {
		return "", fmt.Errorf("host executable %s resolves inside the project tree", name)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.Mode().IsRegular() || unix.Access(resolved, unix.X_OK) != nil {
		return "", fmt.Errorf("host executable %s is unavailable", name)
	}
	return path, nil
}

func (saved manifest) openProject() (int, error) {
	root, err := unix.Open(string(saved.Project), dirFlags, 0)
	if err != nil {
		return -1, err
	}
	id, err := directoryID(root)
	if err == nil && id != saved.Identity {
		err = errors.New("host project root has changed")
	}
	if err != nil {
		unix.Close(root)
		return -1, err
	}
	return root, nil
}

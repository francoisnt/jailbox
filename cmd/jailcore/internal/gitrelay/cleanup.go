package gitrelay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

// Check before even starting Git. Follow only regular Git pointer files
// and canonical directories, including a linked worktree's shared config.
func checkReviewMounts(ctx context.Context, root string) error {
	sources, err := podman.WritableSources(ctx, podman.CLI{})
	if err != nil {
		return err
	}
	check := func(path string) error {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || resolved != path {
			return errors.New("could not verify host repository path")
		}
		for _, source := range sources {
			if source == "/" || atOrBelow(path, source) || atOrBelow(source, path) {
				return errors.New("a container can write to the host repository")
			}
		}
		return nil
	}
	if err := check(root); err != nil {
		return err
	}
	dir := filepath.Join(root, ".git")
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		dir, err = gitPointer(dir, "gitdir: ")
		if err != nil {
			return err
		}
		if err := check(dir); err != nil {
			return err
		}
	}
	if info, err := os.Lstat(filepath.Join(dir, "config.worktree")); !os.IsNotExist(err) && (err != nil || !info.Mode().IsRegular()) {
		return errors.New("unsafe Git worktree settings")
	}
	common := filepath.Join(dir, "commondir")
	if _, err := os.Lstat(common); !os.IsNotExist(err) {
		dir, err = gitPointer(common, "")
		if err != nil {
			return err
		}
		if err := check(dir); err != nil {
			return err
		}
	}
	config := filepath.Join(dir, "config")
	if info, err := os.Lstat(config); err != nil || !info.Mode().IsRegular() {
		return errors.New("unsafe Git configuration file")
	}
	return nil
}

func gitPointer(path, prefix string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return "", errors.New("unsafe Git directory pointer")
	}
	data, err := os.ReadFile(path)
	target, ok := strings.CutPrefix(strings.TrimRight(string(data), "\r\n"), prefix)
	if err != nil || !ok || target == "" || strings.ContainsAny(target, "\x00\r\n") {
		return "", errors.New("invalid Git directory pointer")
	}
	if !filepath.IsAbs(target) {
		target = filepath.Dir(path) + "/" + target
	}
	// Resolve before cleaning so a symlink followed by .. cannot change the target.
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || resolved != filepath.Clean(target) {
		return "", errors.New("could not verify Git directory pointer")
	}
	return resolved, nil
}

// remote remove updates tracking refs. core.hooksPath disables hook files,
// but Git can also read hooks from config. A sandbox can point a local
// include at a file it still controls and change it after inspection.
func checkRemovalConfig(ctx context.Context, git, root string) error {
	// Inspect repository settings without following includes first. The
	// second query also sees the developer's global and conditional hooks.
	local := localInspection(ctx, git, root, "--git-dir=.git", "--work-tree="+root, "config", "--no-includes", "--null", "--name-only", "--list")
	effective := registrationGit(ctx, git, root, "--git-dir=.git", "--work-tree="+root, "config", "--includes", "--null", "--name-only", "--list")
	for _, cmd := range []*relayCommand{local, effective} {
		keys, err := inspectionOutput(cmd)
		if err != nil || len(keys) == 0 || keys[len(keys)-1] != 0 {
			return errors.New("could not verify host Git settings")
		}
		for key := range strings.SplitSeq(string(keys), "\x00") {
			if strings.HasPrefix(key, "hook.") {
				return errors.New("host Git config defines hooks")
			}
			if cmd == local && (key == "include.path" || strings.HasPrefix(key, "includeif.")) {
				return errors.New("repository Git settings include another file")
			}
		}
	}
	return nil
}

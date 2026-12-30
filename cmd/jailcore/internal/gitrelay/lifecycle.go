package gitrelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/francoisnt/jailbox/internal/hostinputs"
	"golang.org/x/sys/unix"
)

type CacheKind string

const (
	MirrorCache   CacheKind = "mirror"
	IncomingCache CacheKind = "incoming"
	ServedCache   CacheKind = "served"
	RetainedCache CacheKind = "retained-reviews"
)

// StateLayout is the private project-scoped relay directory. Only ClonePath
// is intended to be mounted. Its sibling caches have disjoint names, even
// for Git remotes containing slashes or long names.
type StateLayout struct {
	root string
}

func OpenStateLayout(root string) (StateLayout, error) {
	if !filepath.IsAbs(root) {
		return StateLayout{}, errors.New("Git relay state path must be absolute")
	}
	var info unix.Stat_t
	if err := unix.Lstat(root, &info); err != nil || info.Mode != unix.S_IFDIR|0700 || info.Uid != uint32(os.Getuid()) {
		return StateLayout{}, errors.New("Git relay state must be a private directory")
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return StateLayout{}, errors.New("could not resolve Git relay state")
	}
	return StateLayout{root: canonical}, nil
}

func (state StateLayout) ClonePath() string {
	if state.root == "" {
		return ""
	}
	return filepath.Join(state.root, "clone")
}

// PrepareClone either creates the initial sandbox clone or preserves an
// existing one without running Git in it. The created result belongs to the
// caller's launch rollback inventory, not to the cache recovery machinery.
func (state StateLayout) PrepareClone(ctx context.Context, git string, checkout Checkout, remotes []string, hidden ...string) (bool, error) {
	path := state.ClonePath()
	if path == "" {
		return false, errors.New("Git relay state is not initialized")
	}
	info, err := os.Lstat(path)
	if err == nil {
		if !info.IsDir() {
			return false, errors.New("sandbox clone must be a real directory")
		}
		return false, nil
	}
	if !os.IsNotExist(err) {
		return false, errors.New("could not inspect sandbox clone state")
	}
	// Only a new clone needs the hidden-path check bound to its exact
	// selected commit. Launch preflight checks the current host separately.
	if err := ValidateHiddenPaths(ctx, git, checkout.Root, checkout.Commit, hidden); err != nil {
		return false, err
	}
	if err := CreateClone(ctx, git, checkout, path, remotes); err != nil {
		return false, err
	}
	return true, nil
}

func (state StateLayout) CachePath(kind CacheKind, remote string) (string, error) {
	if state.root == "" {
		return "", errors.New("Git relay state is not initialized")
	}
	var name string
	switch kind {
	case MirrorCache:
		if remote == "" {
			return "", errors.New("mirror requires a host remote name")
		}
		digest := sha256.Sum256([]byte(remote))
		name = "mirror-" + hex.EncodeToString(digest[:])
	case IncomingCache, ServedCache, RetainedCache:
		if remote != "" {
			return "", errors.New("review storage does not select a remote")
		}
		name = string(kind)
	default:
		return "", errors.New("unknown Git relay cache kind")
	}
	return filepath.Join(state.root, name), nil
}

// ReplaceDamagedCache is an explicit recovery operation, not a fallback for
// an arbitrary failed inspection. The caller has diagnosed the damage and
// holds the relevant cache lock. The typed cache location cannot select the
// sandbox clone. Prepare the replacement before moving existing data aside.
// A recreated review cache has no previously checked state; a seeded mirror
// still needs a successful upstream refresh before it can be served.
func (state StateLayout) ReplaceDamagedCache(ctx context.Context, git string, checkout Checkout, kind CacheKind, remote string) error {
	if kind == IncomingCache {
		incoming, err := state.CachePath(kind, remote)
		if err != nil {
			return err
		}
		lock, err := acquireLock(ctx, incoming+".view.lock", unix.LOCK_EX, nil, nil)
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	return state.replaceDamagedCache(ctx, git, checkout, kind, remote, remote)
}

func (state StateLayout) replaceDamagedCache(ctx context.Context, git string, checkout Checkout, kind CacheKind, remote, seedRemote string) (err error) {
	destination, err := state.CachePath(kind, remote)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	project, err := filepath.EvalSymlinks(checkout.Root)
	if err != nil || hostinputs.WithinProject(project, state.root) || hostinputs.WithinProject(state.root, project) {
		return errors.New("Git relay recovery state must be outside the host checkout")
	}
	if _, err := os.Lstat(destination); os.IsNotExist(err) {
		return CreateBareRepository(ctx, git, checkout, destination, seedRemote)
	} else if err != nil {
		return errors.New("could not inspect damaged Git relay cache")
	}
	staging, err := os.MkdirTemp(state.root, ".recovery-")
	if err != nil {
		return fmt.Errorf("could not prepare Git relay recovery: %w", err)
	}
	preserve := false
	defer func() {
		if !preserve {
			if cleanupErr := os.RemoveAll(staging); cleanupErr != nil {
				err = errors.Join(err, fmt.Errorf("could not clean up Git relay recovery: %w", cleanupErr))
			}
		}
	}()
	replacement := filepath.Join(staging, "replacement")
	old := filepath.Join(staging, "old")
	if err := CreateBareRepository(ctx, git, checkout, replacement, seedRemote); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(destination, old); err != nil {
		return fmt.Errorf("could not set damaged Git relay cache aside: %w", err)
	}
	if err := os.Rename(replacement, destination); err != nil {
		if restoreErr := os.Rename(old, destination); restoreErr != nil {
			preserve = true
			return errors.Join(err, fmt.Errorf("could not restore old Git relay cache; preserved in %s: %w", staging, restoreErr))
		}
		return fmt.Errorf("could not publish recovered Git relay cache: %w", err)
	}
	return nil
}

package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const spaceAdvice = "Free space on the affected filesystem, keeping the sandbox clone and relay data intact to preserve your work."

// Keep only the tail of private Git stderr. Inspect it only on failure and
// never include paths, credentials or other child output in the diagnostic.
type gitDiagnostic []byte

func (d *gitDiagnostic) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if n >= limit {
		*d = append((*d)[:0], p[n-limit:]...)
	} else {
		*d = append(*d, p...)
		if len(*d) > limit {
			*d = (*d)[len(*d)-limit:]
		}
	}
	return n, nil
}

func (cmd *relayCommand) runWrite() error {
	var diagnostic gitDiagnostic
	cmd.Stderr = &diagnostic
	err := cmd.Run()
	if err != nil {
		for line := range strings.Lines(string(diagnostic)) {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "remote:") && strings.HasSuffix(line, "No space left on device") {
				return errors.Join(err, unix.ENOSPC)
			}
		}
	}
	return err
}

// Preserve wrapped filesystem errors from Go writes as well as Git failures.
func storageError(err error) error {
	if errors.Is(err, unix.ENOSPC) {
		return fmt.Errorf("%w. %s", err, spaceAdvice)
	}
	return err
}

func writeFailure(message string, cause error) error {
	if errors.Is(cause, unix.ENOSPC) {
		return errors.New(message + ": no space left on device. " + spaceAdvice)
	}
	return errors.New(message)
}

// requireBareRepository establishes the local storage assumptions used by the
// history checker and checked publication. A borrowed object store could
// expose objects that were never checked for this repository.
func requireBareRepository(ctx context.Context, git, repository string) error {
	for _, directory := range []string{repository, filepath.Join(repository, "objects")} {
		info, err := os.Lstat(directory)
		if err != nil || !info.IsDir() {
			return errors.New("Git relay state must use real repository and object directories")
		}
	}
	for _, name := range []string{"alternates", "http-alternates"} {
		if _, err := os.Lstat(filepath.Join(repository, "objects", "info", name)); !os.IsNotExist(err) {
			return errors.New("Git relay repository must not use alternate object storage")
		}
	}
	bare, err := localGit(ctx, git, repository, "", "rev-parse", "--is-bare-repository")
	if err != nil {
		return err
	}
	if string(bare) != "true\n" {
		return errors.New("Git relay state must be a private bare repository")
	}
	return nil
}

// prepareRepository owns its staging directory. The caller owns and serializes
// operations on the private state parent. An existing repository is never
// replaced, and Git only runs in unpublished storage during preparation.
func prepareRepository(ctx context.Context, project, destination string, prepare func(string, string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(destination))
	if err != nil {
		return fmt.Errorf("cannot resolve Git relay state: %w", err)
	}
	destination = filepath.Join(parent, filepath.Base(destination))
	root, err := filepath.EvalSymlinks(project)
	if err != nil {
		return fmt.Errorf("cannot resolve host checkout: %w", err)
	}
	if root == string(filepath.Separator) || atOrBelow(destination, root) || atOrBelow(root, destination) {
		return errors.New("Git relay state must be outside the host checkout")
	}
	checkMissing := func() error {
		if _, err := os.Lstat(destination); !os.IsNotExist(err) {
			return errors.New("Git relay destination already exists or cannot be inspected")
		}
		return nil
	}
	if err := checkMissing(); err != nil {
		return err
	}
	temporary, err := os.MkdirTemp(parent, ".gitrelay-")
	if err != nil {
		return fmt.Errorf("cannot prepare Git relay repository: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(temporary); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("could not remove incomplete Git relay repository: %w", cleanupErr))
		}
	}()
	if err := prepare(root, temporary); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkMissing(); err != nil {
		return err
	}
	if err := os.Rename(temporary, destination); err != nil {
		return fmt.Errorf("could not publish Git relay repository: %w", err)
	}
	return nil
}

// CreateBareRepository creates an independent, empty repository using the host
// checkout's object format. It is suitable for incoming and served storage.
// Supplying a host-selected remote name seeds a mirror with exactly that
// remote's local tracking branches. Such a seed is only a cache: it is not a
// verified upstream snapshot and must not be advertised before refresh.
func CreateBareRepository(ctx context.Context, git string, checkout Checkout, destination, seedRemote string) error {
	if !filepath.IsAbs(git) || !filepath.IsAbs(checkout.Root) || !filepath.IsAbs(destination) || !validObjectID(checkout.Commit) {
		return errors.New("invalid bare Git relay repository input")
	}
	format := "sha1"
	if len(checkout.Commit) == 64 {
		format = "sha256"
	}
	return prepareRepository(ctx, checkout.Root, destination, func(root, temporary string) error {
		if err := gitCommand(ctx, git, temporary, "", "init", "--bare", "--template=", "--object-format="+format).runWrite(); err != nil {
			return writeFailure("could not initialize independent Git relay repository", err)
		}
		if err := gitCommand(ctx, git, temporary, "", "config", "--local", "gc.autoDetach", "false").runWrite(); err != nil {
			return writeFailure("could not configure Git relay repository maintenance", err)
		}
		if seedRemote == "" {
			return nil
		}
		return seedTrackingBranches(ctx, git, root, temporary, seedRemote, "refs/heads/")
	})
}

// seedTrackingBranches copies a host remote's tracking branches, below
// destination, from the host checkout. Symbolic refs such as the tracking
// HEAD are skipped. Overlapping remote names leave the optional seed out.
func seedTrackingBranches(ctx context.Context, git, root, repository, remote, destination string) error {
	// Read remote names only, not remote addresses or authentication settings.
	remotes, err := gitCommand(ctx, git, root, "", "remote").Output()
	if err != nil {
		return errors.New("could not list host Git remote names")
	}
	found, ambiguous := false, false
	for _, name := range strings.Split(strings.TrimSuffix(string(remotes), "\n"), "\n") {
		if name == remote {
			found = true
		} else if name != "" && (atOrBelow(name, remote) || atOrBelow(remote, name)) {
			// A remote name containing a slash may overlap another remote's
			// tracking branch namespace. Omit the optional seed in that case.
			ambiguous = true
		}
	}
	if !found {
		return errors.New("could not seed an unknown host Git remote")
	}
	if ambiguous {
		return nil
	}
	prefix := "refs/remotes/" + remote + "/"
	output, err := gitCommand(ctx, git, root, "", "for-each-ref", "--format=%(refname)%00%(symref)", prefix).Output()
	if err != nil {
		return errors.New("could not list host tracking branches")
	}
	var refspecs strings.Builder
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if line == "" {
			continue
		}
		ref, symbolic, ok := strings.Cut(line, "\x00")
		branch, matches := strings.CutPrefix(ref, prefix)
		if !ok || !matches || branch == "" {
			return errors.New("invalid host tracking branch inventory")
		}
		if symbolic != "" {
			continue // This includes the tracking remote's symbolic HEAD.
		}
		refspecs.WriteString("+" + ref + ":" + destination + branch + "\n")
	}
	if refspecs.Len() == 0 {
		return nil
	}
	// The only address is the local, host-selected checkout. A normal fetch
	// transfers objects independently, rather than linking or borrowing files.
	fetch := gitCommand(ctx, git, repository, "file", "--no-replace-objects", "fetch", "--atomic", "--no-tags",
		"--no-auto-gc", "--no-write-fetch-head", "--stdin", "--", root)
	fetch.Stdin = strings.NewReader(refspecs.String())
	if err := fetch.runWrite(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return writeFailure("could not seed independent Git relay repository", err)
	}
	return nil
}

// brokenHistory is an on-failure connectivity check, not a full fsck on
// every transfer. Rebuild only a cache whose own object graph cannot be read.
func brokenHistory(ctx context.Context, git, repository string) bool {
	if ctx.Err() != nil {
		return false
	}
	if requireBareRepository(ctx, git, repository) != nil {
		return ctx.Err() == nil
	}
	cmd := gitCommand(ctx, git, repository, "", "--no-replace-objects", "--git-dir="+repository,
		"fsck", "--connectivity-only", "--no-dangling", "--no-reflogs")
	err := cmd.Run()
	var exit *exec.ExitError
	return ctx.Err() == nil && errors.As(err, &exit) && exit.ExitCode() > 0
}

// maintainCache runs foreground automatic gc while its operation lock is held.
// An advisory maintenance failure never changes a completed transfer result.
func maintainPinnedCache(ctx context.Context, git, repository string, diagnostics io.Writer) {
	lock, err := openPrivateLock(repository+".view.lock", true)
	if err != nil {
		return
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil {
		maintainCache(ctx, git, repository, diagnostics)
	}
}

func maintainCache(ctx context.Context, git, repository string, diagnostics io.Writer) {
	if ctx.Err() != nil {
		return
	}
	cmd := gitCommand(ctx, git, repository, "", "-c", "gc.autoDetach=false", "-c", "maintenance.autoDetach=false", "-c", "gc.pruneExpire=2.days.ago",
		"--git-dir="+repository, "gc", "--auto")
	if err := cmd.runWrite(); err != nil && ctx.Err() == nil {
		fmt.Fprintln(diagnostics, writeFailure("jailbox: Git relay cache maintenance did not complete", err))
	}
}

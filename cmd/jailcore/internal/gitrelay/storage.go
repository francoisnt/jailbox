package gitrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/diagnostic"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"golang.org/x/sys/unix"
)

const historyRecordLimit = 64 << 20

// Check the encoded size before replacing a completed view. Its tips
// remain usable even if the fetch already pruned the corresponding refs.
func writeHistoryRecord(directory, name string, record any) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > historyRecordLimit {
		return fmt.Errorf("the %s record exceeds 64 MiB; the relay cannot save this many Git history tips", name)
	}
	return privatefile.Write(directory, name, data, 0600)
}

const spaceAdvice = "Free space on the affected filesystem, keeping the sandbox clone and relay data intact to preserve your work. Then try again."

// Git can report a failed write on a full disk without naming the cause, for
// example "couldn't close 'HEAD.lock'". Little remaining space suggests the
// cause but does not prove it.
var errLowSpace = errors.New("the filesystem is almost full, which may be the cause")

const lowSpace = 1 << 20

// Tests replace this to simulate a full filesystem.
var availableSpace = func(path string) (uint64, error) {
	var info unix.Statfs_t
	if err := unix.Statfs(path, &info); err != nil {
		return 0, err
	}
	return info.Bavail * uint64(info.Bsize), nil
}

// Never include paths, credentials or other private Git output in the result.
func explainWrite(err error, output []byte, available func() (uint64, error)) error {
	for line := range strings.Lines(string(output)) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "remote:") && strings.HasSuffix(line, "No space left on device") {
			return errors.Join(err, unix.ENOSPC)
		}
	}
	if free, statErr := available(); statErr == nil && free < lowSpace {
		return errors.Join(err, errLowSpace)
	}
	return err
}

func (cmd *relayCommand) runWrite() error {
	var output diagnostic.Tail
	if cmd.Stderr != nil {
		cmd.Stderr = io.MultiWriter(cmd.Stderr, &output)
	} else {
		cmd.Stderr = &output
	}
	err := cmd.Run()
	if err == nil {
		return nil
	}
	destination := cmd.destination
	if destination == "" {
		destination = cmd.Dir
	}
	return explainWrite(err, output, func() (uint64, error) { return availableSpace(destination) })
}

// reportStorage adds recovery advice to a transfer that returns only Git's exit status.
func reportStorage(diagnostics io.Writer, err error) {
	switch {
	case errors.Is(err, unix.ENOSPC):
		fmt.Fprintln(diagnostics, "jailbox: no space left on device.", spaceAdvice)
	case errors.Is(err, errLowSpace):
		fmt.Fprintf(diagnostics, "jailbox: %v. %s\n", errLowSpace, spaceAdvice)
	}
}

// Preserve wrapped filesystem errors from Go writes as well as Git failures.
func storageError(err error) error {
	if errors.Is(err, unix.ENOSPC) || errors.Is(err, errLowSpace) {
		return fmt.Errorf("%w. %s", err, spaceAdvice)
	}
	return err
}

func writeFailure(message string, cause error) error {
	if errors.As(cause, new(incompleteHistory)) {
		return cause
	}
	switch {
	case errors.Is(cause, unix.ENOSPC):
		return errors.New(message + ": no space left on device. " + spaceAdvice)
	case errors.Is(cause, errLowSpace):
		return errors.New(message + ": " + errLowSpace.Error() + ". " + spaceAdvice)
	}
	return errors.New(message)
}

var errMissingRepository = errors.New("missing Git relay repository or required component")

// requireBareRepository establishes the local storage assumptions used by the
// history checker and checked publication. A borrowed object store could
// expose objects that were never checked for this repository.
func requireBareRepository(ctx context.Context, git, repository string) error {
	for _, name := range []string{"", "objects", "HEAD"} {
		info, err := os.Lstat(filepath.Join(repository, name))
		if os.IsNotExist(err) {
			return errMissingRepository
		}
		if err != nil || (name != "HEAD" && !info.IsDir()) || (name == "HEAD" && !info.Mode().IsRegular()) {
			return errors.New("required repository files are inaccessible or unsafe")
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
	if hostinputs.WithinProject(root, parent) || atOrBelow(root, destination) {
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
	temporary, err := os.MkdirTemp(parent, repositoryTempPrefix)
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
	return prepareRepository(ctx, checkout.Root, destination, func(root, temporary string) error {
		if err := initBare(ctx, git, temporary, checkout); err != nil {
			return err
		}
		if seedRemote == "" {
			return nil
		}
		repos := repositoryCopy{git: git, source: root, destination: temporary}
		return repos.importRefs(ctx, []string{seedRemote}, nil)
	})
}

// repositoryCopy distinguishes the read-only source from the repository Git may write.
type repositoryCopy struct {
	git, source, destination string
}

// Import all tags and served tracking branches together for a clone.
// A mirror instead seeds only its own unambiguous tracking namespace.
func (r repositoryCopy) importRefs(ctx context.Context, served []string, warnings io.Writer) error {
	clone := warnings != nil
	var prefixes []string
	if len(served) > 0 {
		names, err := gitCommand(ctx, r.git, r.source, "", "remote").Output()
		if err != nil {
			return errors.New("could not list host Git remote names")
		}
		all := strings.Split(strings.TrimSuffix(string(names), "\n"), "\n")
		for _, remote := range served {
			if !slices.Contains(all, remote) {
				return errors.New("could not seed an unknown host Git remote")
			}
			if !slices.ContainsFunc(all, func(other string) bool {
				return other != remote && (atOrBelow(other, remote) || atOrBelow(remote, other))
			}) {
				prefixes = append(prefixes, "refs/remotes/"+remote+"/")
			}
		}
	}
	args := []string{"for-each-ref", "--format=%(refname)%00%(symref)"}
	if clone {
		args = append(args, "refs/tags/")
	} else if len(prefixes) == 0 {
		return nil
	}
	output, err := gitCommand(ctx, r.git, r.source, "", append(args, prefixes...)...).Output()
	if err != nil {
		return errors.New("could not list host tracking branches and tags")
	}
	var refspecs strings.Builder
	for line := range strings.Lines(string(output)) {
		ref, symbolic, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\x00")
		if !ok {
			return errors.New("invalid host tracking branch inventory")
		}
		if symbolic != "" && !strings.HasPrefix(ref, "refs/tags/") {
			continue
		}
		dst := ref
		if !clone {
			dst = "refs/heads/" + strings.TrimPrefix(ref, prefixes[0])
		}
		refspecs.WriteString("+" + ref + ":" + dst + "\n")
	}
	if refspecs.Len() == 0 {
		return nil
	}
	// The only address is the local, host-selected checkout. A normal fetch
	// transfers objects independently, rather than linking or borrowing files.
	fetch := gitCommand(ctx, r.git, r.destination, "file", "--no-replace-objects", "-c", "fetch.unpackLimit=1", "fetch", "--atomic", "--no-tags",
		"--no-auto-gc", "--no-write-fetch-head", "--stdin", "--", r.source)
	fetch.Stdin = strings.NewReader(refspecs.String())
	if !clone {
		// An optional seed cannot establish trust.
		warnings = io.Discard
	}
	if err := fetch.fetchHistory("the host checkout", warnings); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return writeFailure("could not seed independent Git relay repository", err)
	}
	return nil
}

type cacheInspectionError struct {
	path  string
	cause error
}

func (e cacheInspectionError) Error() string {
	return fmt.Sprintf("could not inspect Git relay cache %q: %v. See docs/development.md#relay-cache-recovery", e.path, e.cause)
}

func (e cacheInspectionError) Unwrap() error { return e.cause }

// Only a missing repository or required component authorizes replacement.
// A failed Git query cannot distinguish damage from lost access.
func needsRepository(ctx context.Context, git, path string) (bool, error) {
	err := requireBareRepository(ctx, git, path)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if errors.Is(err, errMissingRepository) {
		return true, nil
	}
	if err != nil {
		return false, cacheInspectionError{path, err}
	}
	return false, nil
}

func (state StateLayout) ensureCache(ctx context.Context, git string, checkout Checkout, kind CacheKind, remote string) error {
	path, err := state.CachePath(kind, remote)
	if err != nil {
		return err
	}
	replace, err := needsRepository(ctx, git, path)
	if err != nil || !replace {
		return err
	}
	return state.ReplaceDamagedCache(ctx, git, checkout, kind, remote)
}

// Run only after an operation fails. Git also exits 2 for unreadable
// objects. Require a complete missing-object report with no read errors.
func brokenHistory(ctx context.Context, git, repository string) (bool, error) {
	if replace, err := needsRepository(ctx, git, repository); err != nil || replace {
		return replace, err
	}
	cmd := localGitCommand(ctx, git, repository, "fsck", "--connectivity-only", "--no-dangling", "--no-reflogs", "--no-progress")
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	var warnings bytes.Buffer
	cmd.Stderr = &warnings
	output, err := cmd.Output()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	uncertain := cacheInspectionError{repository, errors.New("could not verify Git object connectivity")}
	for line := range strings.Lines(warnings.String()) {
		if !strings.HasPrefix(line, "notice: HEAD points to an unborn branch (") && line != "notice: No default references\n" {
			return false, uncertain
		}
	}
	if err == nil && len(output) == 0 {
		return false, nil
	}
	if !exitCode(err, 2) || !bytes.HasSuffix(output, []byte{'\n'}) {
		return false, uncertain
	}
	missing := false
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		if len(fields) == 5 && strings.HasPrefix(line, "broken link from ") && validObjectID(fields[4]) {
			continue
		}
		if len(fields) != 3 || !validObjectID(fields[2]) || !slices.Contains([]string{"blob", "tree", "commit", "tag"}, fields[1]) {
			return false, uncertain
		}
		switch fields[0] {
		case "to":
		case "missing":
			id := fields[2]
			if _, err := os.Lstat(filepath.Join(repository, "objects", id[:2], id[2:])); !os.IsNotExist(err) {
				return false, uncertain
			}
			missing = true
		default:
			return false, uncertain
		}
	}
	if !missing || !readablePacks(repository) {
		return false, uncertain
	}
	return true, nil
}

// Git can silently miss packed objects when the directory lacks search
// permission or an index cannot be opened. Check both halves of each pair
// before treating a missing object as evidence for destructive recovery.
func readablePacks(repository string) bool {
	dir := filepath.Join(repository, "objects", "pack")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	if _, err := os.Stat(dir + "/."); err != nil {
		return false
	}
	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		if ext != ".pack" && ext != ".idx" {
			continue
		}
		if !entry.Type().IsRegular() {
			return false
		}
		path := filepath.Join(dir, entry.Name())
		other := ".pack"
		if ext == ".pack" {
			other = ".idx"
		}
		if _, err := os.Lstat(strings.TrimSuffix(path, ext) + other); err != nil {
			return false
		}
		file, err := os.Open(path)
		if err != nil {
			return false
		}
		var first [1]byte
		_, readErr := io.ReadFull(file, first[:])
		if err := file.Close(); err != nil || readErr != nil {
			return false
		}
	}
	return true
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

func initBare(ctx context.Context, git, temporary string, checkout Checkout) error {
	format := gitObjectFormat(len(checkout.Commit))
	if err := gitCommand(ctx, git, temporary, "", "init", "--bare", "--template=", "--object-format="+format).runWrite(); err != nil {
		return writeFailure("could not initialize independent Git relay repository", err)
	}
	// This is Git's freshly initialized private repository. Append only
	// fixed settings, keeping the format and filesystem settings Git chose.
	config, err := os.OpenFile(filepath.Join(temporary, "config"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	_, err = io.WriteString(config, "\n[gc]\n autoDetach = false\n")
	if err := errors.Join(err, config.Close()); err != nil {
		return writeFailure("could not configure Git relay repository maintenance", err)
	}
	return nil
}

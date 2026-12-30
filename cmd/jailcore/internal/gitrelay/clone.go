package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/internal/gitversion"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// Checkout captures the host's committed branch at launch. It does not inspect
// the working tree or read the sandbox clone.
type Checkout struct {
	Root   string
	Branch string
	Commit string
}

func relayGitSupported(output []byte) bool { return gitversion.AtLeast(output, 2, 34) }

const gitVersionAdvice = "Git relay requires host Git 2.34 or newer; install or upgrade Git and check PATH"

// DetectCheckout distinguishes a non-Git project from an unusable checkout.
// A .git file also identifies a linked worktree. Only host-selected paths are
// accepted: the sandbox supplies neither the executable nor the checkout.
func DetectCheckout(ctx context.Context, git, project string) (*Checkout, error) {
	return detectCheckout(ctx, git, project, true)
}

func detectCheckout(ctx context.Context, git, project string, needBranch bool) (*Checkout, error) {
	if !filepath.IsAbs(project) {
		return nil, errors.New("Git relay project path must be absolute")
	}
	root, err := filepath.EvalSymlinks(project)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve project path: %w", err)
	}
	marker, err := hostinputs.CheckoutMarkerRoot(root)
	if err != nil {
		return nil, errors.New("could not inspect project Git checkout; check directory permissions and Git metadata")
	}
	if marker == "" {
		return nil, nil
	}
	if !filepath.IsAbs(git) {
		return nil, errors.New(gitVersionAdvice)
	}
	if atOrBelow(git, root) {
		return nil, errors.New("host Git resolves inside the project; fix PATH")
	}
	version, err := gitCommand(ctx, git, root, "", "--version").Output()
	if err != nil || !relayGitSupported(version) {
		return nil, errors.New(gitVersionAdvice)
	}
	top, err := gitCommand(ctx, git, root, "", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return nil, errors.New("could not determine the Git checkout top level; check the checkout and permissions")
	}
	topLevel, err := filepath.EvalSymlinks(strings.TrimSuffix(string(top), "\n"))
	if err != nil {
		return nil, errors.New("could not resolve the Git checkout top level; check the checkout and permissions")
	}
	if topLevel != root {
		return nil, errors.New("select the Git checkout's top level")
	}
	checkout := &Checkout{Root: root}
	// A detached host HEAD does not prevent attaching to an existing clone.
	if needBranch {
		branchRef, err := gitCommand(ctx, git, root, "", "symbolic-ref", "-q", "HEAD").Output()
		if branch, isBranch := strings.CutPrefix(strings.TrimSuffix(string(branchRef), "\n"), "refs/heads/"); err == nil && isBranch {
			checkout.Branch = branch
		}
	}
	// Resolve HEAD without opening the object in a possibly partial clone.
	raw, err := inspectionOutput(localInspection(ctx, git, root, "rev-parse", "--verify", "HEAD"))
	id := strings.TrimSuffix(string(raw), "\n")
	var commit []byte
	if err == nil && validObjectID(id) {
		store, openErr := openInspectionStore(ctx, git, root)
		if openErr != nil {
			return nil, openErr
		}
		defer os.RemoveAll(store.dir)
		commit, err = inspectionOutput(store.command(ctx, git, "rev-parse", "--verify", id+"^{commit}"))
	}
	if err != nil || !validObjectID(strings.TrimSuffix(string(commit), "\n")) {
		return nil, errors.New("cannot read the host HEAD commit. For a new repository, review and commit the intended files on a branch before launching. Otherwise check HEAD and repository access")
	}
	checkout.Commit = strings.TrimSuffix(string(commit), "\n")
	return checkout, nil
}

// CreateClone prepares the sandbox's initial committed work in a private
// staging directory and publishes it only after Git has finished. The caller
// owns the trusted state directory and serializes creation with lifecycle
// operations. It must never invoke this on an existing sandbox clone.
//
// Remotes names the host remotes the relay serves. Their host tracking
// branches are copied so the clone starts with the host's view of them, and
// the branch keeps its host upstream when that upstream is one of them.
func CreateClone(ctx context.Context, git string, checkout Checkout, destination string, remotes []string) error {
	return createClone(ctx, git, checkout, destination, remotes, os.Stderr, nil)
}

func createClone(ctx context.Context, git string, checkout Checkout, destination string, remotes []string, diagnostics io.Writer, filled *FilledCopies) error {
	if !filepath.IsAbs(git) || !filepath.IsAbs(checkout.Root) || !filepath.IsAbs(destination) ||
		!validObjectID(checkout.Commit) {
		return errors.New("invalid Git clone preparation input")
	}
	if checkout.Branch == "" {
		return errors.New("the host checkout has no current branch; check out a branch so jailbox can create the sandbox clone")
	}
	return prepareRepository(ctx, checkout.Root, destination, func(root, temporary string) error {
		if err := prepareClone(ctx, git, checkout, root, temporary, remotes, diagnostics); err != nil {
			return err
		}
		// Verify the checked-out branch and tip in the same pass that
		// identifies the tracking refs available for filling mirrors.
		refs, err := inspectionOutput(gitCommand(ctx, git, temporary, "", "for-each-ref", "--format=%(HEAD)%(refname) %(objectname)", "refs/heads/", "refs/remotes/"))
		if err != nil {
			return errors.New("could not list sandbox clone branches")
		}
		if !strings.HasPrefix(string(refs), "*refs/heads/"+checkout.Branch+" "+checkout.Commit+"\n") {
			return errors.New("host branch changed while creating the sandbox clone; retry launch")
		}
		if filled == nil {
			return nil
		}
		state := StateLayout{root: filepath.Dir(destination)}
		return state.fillCopies(ctx, git, checkout, temporary, remotes, string(refs), filled, diagnostics)
	})
}

// cloneSource names the temporary remote for the host checkout. It is not a
// host remote name the relay serves, so removing it keeps seeded tracking refs.
const cloneSource = "jailbox-clone-source"

func prepareClone(ctx context.Context, git string, checkout Checkout, root, temporary string, remotes []string, diagnostics io.Writer) error {
	// Only Git's local transfer protocol is allowed. No templates, user Git
	// configuration, submodule recursion, hard links or alternate stores.
	clone := gitCommand(ctx, git, temporary, "file", "--no-replace-objects", "clone", "--no-local", "--single-branch", "--no-tags",
		"--no-hardlinks", "--template=", "--no-recurse-submodules", "--origin="+cloneSource,
		"--branch="+checkout.Branch, "--", root, temporary)
	repos := repositoryCopy{git: git, source: root, destination: temporary}
	err := fault.Do("unpublished-clone", clone.runWrite)
	if err != nil {
		err = writeFailure("could not create independent sandbox clone", err)
	} else {
		err = repos.importRefs(ctx, remotes, diagnostics)
	}
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if partialClone(ctx, git, root) {
			return fmt.Errorf("%w\nThe host checkout is configured as a partial clone. Use a full clone or download the missing contents on the host and retry", err)
		}
		return err
	}
	if err := requireComplete(ctx, git, temporary); err != nil {
		return fmt.Errorf("%w. On the host, %s, or use a complete clone. GIT_RELAY=off mounts the host checkout directly and can expose writable Git metadata", err, unshallow)
	}
	// The temporary remote points at the host checkout, not its upstream.
	// Remove it before the sandbox can see or modify the clone.
	if err := gitCommand(ctx, git, temporary, "", "remote", "remove", cloneSource).runWrite(); err != nil {
		return writeFailure("could not remove the temporary sandbox clone remote", err)
	}
	if len(remotes) == 0 {
		return nil
	}
	return repos.copyBranchUpstream(ctx, checkout.Branch, remotes)
}

// This is a hint after a failed clone. Missing or unreadable settings
// cannot establish the cause and must leave the original error intact.
func partialClone(ctx context.Context, git, root string) bool {
	if data, err := optionalConfig(localInspection(ctx, git, root, "config", "--get", "extensions.partialClone")); err == nil && len(data) > 0 {
		return true
	}
	data, err := optionalConfig(localInspection(ctx, git, root, "config", "--null", "--bool", "--get-regexp", `^remote\..+\.promisor$`))
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(data), "\x00") {
		if strings.HasSuffix(line, "\ntrue") {
			return true
		}
	}
	return false
}

// copyBranchUpstream reads only the host repository's own branch settings.
func (r repositoryCopy) copyBranchUpstream(ctx context.Context, branch string, remotes []string) error {
	read := func(key string) (string, error) {
		value, err := optionalConfig(gitCommand(ctx, r.git, r.source, "", "config", "--get", "branch."+branch+"."+key))
		if err != nil {
			return "", fmt.Errorf("could not read branch upstream %s: %w", key, err)
		}
		return strings.TrimSuffix(string(value), "\n"), nil
	}
	remote, err := read("remote")
	if err != nil {
		return err
	}
	merge, err := read("merge")
	if err != nil {
		return err
	}
	if !slices.Contains(remotes, remote) || !strings.HasPrefix(merge, "refs/heads/") {
		return nil
	}
	for key, value := range map[string]string{"remote": remote, "merge": merge} {
		if err := gitCommand(ctx, r.git, r.destination, "", "config", "--local", "branch."+branch+"."+key, value).runWrite(); err != nil {
			return writeFailure("could not record the sandbox clone branch upstream", err)
		}
	}
	return nil
}

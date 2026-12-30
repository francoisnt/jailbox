package gitrelay

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
)

var projectIDPattern = regexp.MustCompile(`^[0-9a-f]{12}$`)

// ReviewRemote is the ownership receipt needed to remove a registration.
// The project identity is supplied by core, not by Git or the sandbox.
type ReviewRemote struct {
	Name    string
	Address string
}

type Registration struct {
	Remote    ReviewRemote
	Available bool
	Created   bool
}

// These commands only read or edit remote definitions in the host checkout.
// Use the host's effective configuration for collision detection, but keep
// repository selection explicit and disable all transports. No fetch or push
// is performed here, and configuration values are never emitted as diagnostics.
func registrationGit(ctx context.Context, git, root string, args ...string) *relayCommand {
	cmd := gitCommand(ctx, git, root, "", args...)
	var environment []string
	for _, entry := range cmd.Env {
		if !strings.HasPrefix(entry, "GIT_CONFIG_GLOBAL=") && !strings.HasPrefix(entry, "GIT_CONFIG_NOSYSTEM=") {
			environment = append(environment, entry)
		}
	}
	for _, entry := range os.Environ() {
		for _, prefix := range []string{"GIT_CONFIG_GLOBAL=", "GIT_CONFIG_SYSTEM=", "GIT_CONFIG_NOSYSTEM=",
			"GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "GIT_CONFIG_PARAMETERS="} {
			if strings.HasPrefix(entry, prefix) {
				environment = append(environment, entry)
				break
			}
		}
	}
	cmd.Env = environment
	return cmd
}

// IdentifyReviewRemote uses Git's worktree directory identity, rather than
// the checkout's basename. Linked worktrees share the main repository config.
func IdentifyReviewRemote(ctx context.Context, git, root, projectID string) (ReviewRemote, error) {
	if !filepath.IsAbs(git) || !filepath.IsAbs(root) || !projectIDPattern.MatchString(projectID) {
		return ReviewRemote{}, errors.New("invalid Git review registration identity")
	}
	gitDir, err := gitCommand(ctx, git, root, "", "rev-parse", "--absolute-git-dir").Output()
	if err != nil {
		return ReviewRemote{}, errors.New("could not determine host Git worktree identity")
	}
	commonDir, err := gitCommand(ctx, git, root, "", "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ReviewRemote{}, errors.New("could not determine common host Git directory")
	}
	directory, err := filepath.EvalSymlinks(strings.TrimSuffix(string(gitDir), "\n"))
	if err != nil {
		return ReviewRemote{}, errors.New("could not resolve host Git worktree identity")
	}
	common, err := filepath.EvalSymlinks(strings.TrimSuffix(string(commonDir), "\n"))
	if err != nil {
		return ReviewRemote{}, errors.New("could not resolve common host Git directory")
	}
	name := "jailbox"
	if directory != common {
		if filepath.Dir(directory) != filepath.Join(common, "worktrees") {
			return ReviewRemote{}, errors.New("unknown linked Git worktree layout")
		}
		name += "-" + filepath.Base(directory)
	}
	remote := ReviewRemote{Name: name, Address: "jailbox::" + projectID}
	if err := validateReviewRemote(ctx, git, root, remote); err != nil {
		return ReviewRemote{}, err
	}
	return remote, nil
}

func validateReviewRemote(ctx context.Context, git, root string, remote ReviewRemote) error {
	id, addressOK := strings.CutPrefix(remote.Address, "jailbox::")
	if !filepath.IsAbs(git) || !filepath.IsAbs(root) || !addressOK || !projectIDPattern.MatchString(id) ||
		(remote.Name != "jailbox" && !strings.HasPrefix(remote.Name, "jailbox-")) || strings.Contains(remote.Name, "/") {
		return errors.New("invalid Git review registration receipt")
	}
	if err := gitCommand(ctx, git, root, "", "check-ref-format", "refs/remotes/"+remote.Name+"/branch").Run(); err != nil {
		return errors.New("invalid Git review remote name")
	}
	return nil
}

func remoteInventory(ctx context.Context, git, root, name string) (exists, overlapping bool, err error) {
	names, err := registrationGit(ctx, git, root, "remote").Output()
	if err != nil {
		return false, false, errors.New("could not inspect host Git remotes")
	}
	for _, existing := range strings.Split(string(names), "\n") {
		if existing == name {
			exists = true
		} else if existing != "" && (atOrBelow(existing, name) || atOrBelow(name, existing)) {
			// A wildcard tracking refspec would overlap another remote's refs.
			// Neither registration nor cleanup may claim that namespace.
			overlapping = true
		}
	}
	return exists, overlapping, nil
}

func remoteValues(ctx context.Context, git, root, key string, direct bool) (string, error) {
	args := []string{"config", "--null"}
	if direct {
		args = append(args, "--local", "--no-includes")
	} else {
		args = append(args, "--includes")
	}
	args = append(args, "--get-all", key)
	output, err := registrationGit(ctx, git, root, args...).Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", nil
		}
		return "", errors.New("could not inspect host Git remote registration")
	}
	return string(output), nil
}

func ownsRemote(ctx context.Context, git, root string, remote ReviewRemote) (bool, error) {
	prefix := "remote." + remote.Name + "."
	// Do not remove user-defined URLs, refspecs, or a definition supplied by
	// an included/global file. Native remote removal must only prune the
	// tracking namespace that jailbox originally registered.
	want := map[string]string{
		"url":     remote.Address + "\x00",
		"fetch":   "+refs/heads/*:refs/remotes/" + remote.Name + "/*\x00",
		"pushurl": "",
	}
	for key, expected := range want {
		for _, direct := range []bool{true, false} {
			got, err := remoteValues(ctx, git, root, prefix+key, direct)
			if err != nil {
				return false, err
			}
			if got != expected {
				return false, nil
			}
		}
	}
	return true, nil
}

// RegisterReviewRemote never overwrites a remote. Available=false reports a
// collision without preventing sandbox work. Created distinguishes a new
// registration from a pre-existing owned registration for launch rollback.
// The caller serializes configuration edits and records the ownership receipt.
func RegisterReviewRemote(ctx context.Context, git, root string, remote ReviewRemote) (Registration, error) {
	return registerReviewRemote(ctx, git, root, remote, nil)
}

func registerReviewRemote(ctx context.Context, git, root string, remote ReviewRemote, beforeCreate func() error) (Registration, error) {
	result := Registration{Remote: remote}
	if err := validateReviewRemote(ctx, git, root, remote); err != nil {
		return result, err
	}
	exists, overlapping, err := remoteInventory(ctx, git, root, remote.Name)
	if err != nil {
		return result, err
	}
	if overlapping {
		return result, nil
	}
	if exists {
		result.Available, err = ownsRemote(ctx, git, root, remote)
		return result, err
	}
	if beforeCreate != nil {
		if err := beforeCreate(); err != nil {
			return result, err
		}
	}
	if err := fault.Do("review-remote-creation", registrationGit(ctx, git, root, "remote", "add", remote.Name, remote.Address).runWrite); err != nil {
		return result, writeFailure("could not register host Git review remote", err)
	}
	result.Created = true
	result.Available, err = ownsRemote(ctx, git, root, remote)
	if err != nil || !result.Available {
		return result, errors.New("could not verify new host Git review remote")
	}
	return result, nil
}

// A safety refusal happens before mutation. Once removal begins, an error
// can mean partial cleanup and --clean must preserve state for retry.
type unsafeRemoval struct{ error }

// RemoveReviewRemote is for explicit cleanup of a recorded registration. The
// caller supplies the receipt rather than recomputing a worktree name from
// mutable state. A missing or changed registration is left alone.
func RemoveReviewRemote(ctx context.Context, git, root string, remote ReviewRemote) (bool, error) {
	err := checkReviewMounts(ctx, root)
	if err == nil {
		err = checkRemovalConfig(ctx, git, root)
	}
	// Cancellation must stop --clean even if inspection failed.
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err != nil {
		return false, unsafeRemoval{err}
	}
	if err := validateReviewRemote(ctx, git, root, remote); err != nil {
		return false, err
	}
	exists, overlapping, err := remoteInventory(ctx, git, root, remote.Name)
	if err != nil || !exists || overlapping {
		return false, err
	}
	owned, err := ownsRemote(ctx, git, root, remote)
	if err != nil || !owned {
		return false, err
	}
	if err := registrationGit(ctx, git, root, "--git-dir=.git", "--work-tree="+root, "-c", "core.hooksPath="+os.DevNull, "-c", "core.fsmonitor=", "remote", "remove", remote.Name).runWrite(); err != nil {
		return false, writeFailure("could not remove host Git review remote", err)
	}
	return true, nil
}

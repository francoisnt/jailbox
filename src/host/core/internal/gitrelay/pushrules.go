package gitrelay

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
)

// PushAllow records the three fixed exceptions to the default push refusals.
// It does not authorize publication or exempt any commit from path checks.
type PushAllow struct {
	Delete       bool
	ForceDefault bool
	Tags         bool
}

type RefUpdate struct {
	Ref string
	Old string
	New string
}

func zeroID(id string) bool {
	return strings.Trim(id, "0") == ""
}

// RefusalReason checks the fixed ref rules against the advertised old value
// and the verified default branch of a single destination. It is a read-only
// check in a trusted bare repository; callers must also check the new history
// and any destination lease before attempting publication. Empty reason with
// no error means only that none of these three rules refuses the request.
func RefusalReason(ctx context.Context, git, repository, defaultRef string, update RefUpdate, allow PushAllow) (string, error) {
	if !filepath.IsAbs(git) || !filepath.IsAbs(repository) ||
		!validObjectID(update.Old) || !validObjectID(update.New) || len(update.Old) != len(update.New) ||
		zeroID(update.Old) && zeroID(update.New) {
		return "", errors.New("invalid Git ref update")
	}
	if err := requireBareRepository(ctx, git, repository); err != nil {
		return "", err
	}
	branch := strings.HasPrefix(update.Ref, "refs/heads/")
	tag := strings.HasPrefix(update.Ref, "refs/tags/")
	if !branch && !tag {
		return "only branch and tag updates are supported", nil
	}
	if _, err := localGit(ctx, git, repository, "", "check-ref-format", update.Ref); err != nil {
		return "", err
	}
	if tag {
		if !allow.Tags {
			return "tag updates require GIT_RELAY_ALLOW=tags", nil
		}
		return "", nil
	}
	if zeroID(update.New) {
		if !allow.Delete {
			return "branch deletion requires GIT_RELAY_ALLOW=delete", nil
		}
		return "", nil
	}
	if zeroID(update.Old) || update.Ref != defaultRef || allow.ForceDefault {
		return "", nil
	}
	cmd := gitCommand(ctx, git, repository, "", "--no-replace-objects", "--git-dir="+repository,
		"merge-base", "--is-ancestor", update.Old, update.New)
	err := cmd.Run()
	if err == nil {
		return "", nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "forced default branch update requires GIT_RELAY_ALLOW=force-default", nil
	}
	return "", errors.New("could not establish default branch ancestry")
}

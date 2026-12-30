package gitrelay

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/internal/hostinputs"
)

type PushAllow = hostinputs.PushAllow

type RefUpdate struct {
	Ref string
	Old string
	New string
}

func zeroID(id string) bool {
	return strings.Trim(id, "0") == ""
}

// RefusalReason checks ref names and permissions. The caller checks
// publication policy and leases against the advertised destination.
func RefusalReason(ctx context.Context, git, repository string, update RefUpdate, allow PushAllow) (string, error) {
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
	if zeroID(update.New) && !allow.Delete {
		return "branch deletion requires GIT_RELAY_ALLOW=delete", nil
	}
	return "", nil
}

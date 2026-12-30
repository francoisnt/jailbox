package forwardclient

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/imagegit"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/gitendpoint"
)

// The ext helper does not see the push refspec. Offer local and tracking
// branches so plain pushes can reuse history from branches besides HEAD.
// Native push.negotiate supplies the exact proposed IDs instead.
func checkPushHaves() string {
	git, err := imagegit.Path()
	if err != nil {
		return ""
	}
	return negotiateCheckHaves(git, forwardproto.RelayURL(buildversion.Version, forwardproto.CheckRemote))
}

func negotiateCheckHaves(git, url string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, git, "config", "--bool", "--get", "push.negotiate").Output()
	if err == nil && strings.TrimSpace(string(output)) == "true" {
		return ""
	}
	args := []string{"-c", "protocol.ext.allow=always", "fetch", "--no-write-fetch-head", "--negotiate-only"}
	if tip := os.Getenv(forwardproto.CheckTipEnv); tip != "" {
		args = append(args, "--negotiation-tip="+tip)
	} else {
		args = append(args, "--negotiation-tip=refs/heads/*", "--negotiation-tip=refs/remotes/*")
		if exec.CommandContext(ctx, git, "rev-parse", "--verify", "--quiet", "HEAD").Run() == nil {
			args = append(args, "--negotiation-tip=HEAD")
		}
	}
	endpoint, env, err := gitendpoint.Pin(os.Environ(), url)
	if err != nil {
		return ""
	}
	negotiate := exec.CommandContext(ctx, git, append(args, "--", endpoint)...)
	negotiate.Env = env
	negotiate.WaitDelay = 250 * time.Millisecond
	output, err = negotiate.Output()
	if err != nil {
		return "" // The push still gets a verdict or its own refusal.
	}
	haves := strings.Fields(string(output))
	return strings.Join(haves[:min(len(haves), forwardproto.CheckHaveLimit)], " ")
}

package gitrelay

import (
	"errors"
	"fmt"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

type Mode string

const (
	ModeHold   Mode = "hold"
	ModeDirect Mode = "direct"
	ModeOff    Mode = "off"
)

// ParseMode accepts only the exact configured spellings. Core applies the
// hold default before the value reaches this package.
func ParseMode(value string) (Mode, error) {
	mode := Mode(value)
	switch mode {
	case ModeHold, ModeDirect, ModeOff:
		return mode, nil
	default:
		return "", errors.New("invalid GIT_RELAY (expected hold, direct or off)")
	}
}

// Authorization describes the immutable host-selected Git permissions for
// one launch. This is a distinct policy, not a host command policy. It is
// deliberately only a decision: no transport or external operation is
// started by checking a request.
type Authorization struct {
	mode    Mode
	remotes map[string]bool
	review  Registration
}

func NewAuthorization(mode Mode, hostRemotes []string, review Registration) (Authorization, error) {
	if _, err := ParseMode(string(mode)); err != nil {
		return Authorization{}, err
	}
	result := Authorization{mode: mode, remotes: make(map[string]bool), review: review}
	for _, name := range hostRemotes {
		if name == "" || name == forwardproto.CheckRemote || result.remotes[name] {
			return Authorization{}, errors.New("invalid host Git remote inventory")
		}
		result.remotes[name] = true
	}
	return result, nil
}

// Check permits only the two native Git transfer directions for the exact
// host-defined remote name. In hold, receive-pack is refused before an
// upstream refresh or object transfer can begin. Unknown input is never
// echoed into a Git protocol diagnostic.
func (authorization Authorization) Check(remote, service string) error {
	if authorization.mode != ModeDirect && authorization.mode != ModeHold {
		return errors.New("Git relay is disabled")
	}
	if remote == forwardproto.CheckRemote {
		switch service {
		case "git-upload-pack", "git-receive-pack":
			return nil
		default:
			return errors.New("unsupported Git relay check service")
		}
	}
	if !authorization.remotes[remote] {
		return errors.New("unknown host Git remote")
	}
	switch service {
	case "git-upload-pack":
		return nil
	case "git-receive-pack":
		if authorization.mode == ModeDirect {
			return nil
		}
		if authorization.review.Available {
			return fmt.Errorf("GIT_RELAY=hold refuses pushes to host remotes; fetch the %s remote on the host to review and publish your work", authorization.review.Remote.Name)
		}
		if authorization.review.Remote.Name != "" {
			return fmt.Errorf("GIT_RELAY=hold refuses pushes to host remotes; the host review remote was not registered because the host already has a remote named %s", authorization.review.Remote.Name)
		}
		return errors.New("GIT_RELAY=hold refuses pushes to host remotes; no host review remote is registered")
	default:
		return errors.New("unsupported Git relay service")
	}
}

package relayconfig

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

const checkRemotePrefix = "remote." + forwardproto.CheckRemote + "."

// ErrCheckRemoteCollision identifies an existing sandbox remote definition
// that jailbox cannot manage.
var ErrCheckRemoteCollision = errors.New("a sandbox Git remote already uses " + forwardproto.CheckRemote)

var relayVersion = regexp.MustCompile(`^(dev|(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*))$`)

func checkRemoteSettings(url string) [][2]string {
	return [][2]string{
		{checkRemotePrefix + "url", url},
		{checkRemotePrefix + "fetch", "+refs/jailbox-none/*:refs/remotes/" + forwardproto.CheckRemote + "/*"},
		{checkRemotePrefix + "skipfetchall", "true"},
		// Older Git uses skipDefaultUpdate for fetch --all.
		{checkRemotePrefix + "skipdefaultupdate", "true"},
	}
}

func isManagedCheckRemote(entries []string) bool {
	for _, entry := range entries {
		url, found := strings.CutPrefix(entry, checkRemotePrefix+"url\n")
		if found {
			// A retained clone can still point at a helper from a previous install.
			command, ok := strings.CutPrefix(url, "ext::"+forwardproto.ContainerHelper+" ")
			version, _, _ := strings.Cut(command, " ")
			return ok && relayVersion.MatchString(version) &&
				matchesCheckRemote(entries, forwardproto.RelayURL(version, forwardproto.CheckRemote))
		}
	}
	return false
}

func matchesCheckRemote(entries []string, url string) bool {
	settings := checkRemoteSettings(url)
	if len(entries) != len(settings) {
		return false
	}
	for _, pair := range settings {
		if !slices.Contains(entries, pair[0]+"\n"+pair[1]) {
			return false
		}
	}
	return true
}

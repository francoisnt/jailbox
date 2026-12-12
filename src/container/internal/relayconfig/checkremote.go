package relayconfig

import (
	"errors"
	"fmt"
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

func effectiveCheckSettings(run func(...string) ([]byte, error)) ([]string, error) {
	settings, err := run("config", "--includes", "--null", "--get-regexp", "^"+regexp.QuoteMeta(checkRemotePrefix))
	if err != nil {
		return nil, fmt.Errorf("could not read effective sandbox Git check remote: %w", err)
	}
	return strings.Split(strings.TrimSuffix(string(settings), "\x00"), "\x00"), nil
}

func verifyCheckRemote(run func(...string) ([]byte, error)) error {
	settings, err := effectiveCheckSettings(run)
	if err != nil {
		return err
	}
	url := relayURL(forwardproto.CheckRemote)
	if !matchesCheckRemote(settings, url) {
		return ErrCheckRemoteCollision
	}
	pushURL, err := run("remote", "get-url", "--push", "--all", forwardproto.CheckRemote)
	if err != nil {
		return fmt.Errorf("could not resolve sandbox Git check push URL: %w", err)
	}
	if string(pushURL) != url+"\n" {
		return errors.New("sandbox Git remote " + forwardproto.CheckRemote +
			" does not push to the check endpoint; remove its URL rewrite and retry")
	}
	return nil
}

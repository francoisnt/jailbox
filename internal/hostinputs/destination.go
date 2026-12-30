package hostinputs

import (
	"net/url"
	"regexp"
	"strings"
)

var simpleAddress = regexp.MustCompile(`^[a-zA-Z0-9._/+:~-]+$`)
var scpAddress = regexp.MustCompile(`^(?:git@)?([a-zA-Z0-9.-]+):([a-zA-Z0-9._/~-]+)$`)

// Only display a narrowly recognized address. In particular, never fall
// back to printing an unparseable URL or a custom helper command.
func Destination(address string) (string, bool) {
	if !strings.Contains(address, "::") && !strings.Contains(address, "://") {
		if m := scpAddress.FindStringSubmatch(address); m != nil {
			return m[1] + ":" + m[2], true
		}
	}
	if !strings.Contains(address, ":") && simpleAddress.MatchString(address) {
		return address, true
	}
	u, err := url.Parse(address)
	if err == nil && u.Opaque == "" && simpleAddress.MatchString(u.Hostname()) {
		switch u.Scheme {
		case "https", "http", "git", "ssh":
			prefix := u.Scheme + "://" + u.Host
			if (u.User == nil || u.Scheme == "ssh" && u.User.String() == "git") && simpleAddress.MatchString(strings.TrimPrefix(address, "ssh://git@")) && !strings.ContainsAny(address, "?#%") {
				return prefix + u.Path, true
			}
			return prefix + "/…", false
		}
	}
	if strings.HasPrefix(address, "file:///") && simpleAddress.MatchString(address) {
		return address, true
	}
	return "unrecognized destination (details hidden)", false
}

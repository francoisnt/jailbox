package podman

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var minimumVersion = [3]int{4, 9, 3}

// Compare the numeric release, allowing development and vendor suffixes.
var release = regexp.MustCompile(`^([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+][a-zA-Z0-9][a-zA-Z0-9.+_-]*)?$`)

func CheckVersion(ctx context.Context, engine Engine) error {
	// Podman resolves Server.Version against the local engine when there
	// is no separate server. A failed remote query can still print a
	// client version, so check the exit status before reading stdout.
	data, err := engine.Output(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return fmt.Errorf("could not query Podman version: %w", err)
	}
	installed := strings.TrimSpace(string(data))
	match := release.FindStringSubmatch(installed)
	if match == nil {
		return fmt.Errorf("could not read Podman version from 'podman version'")
	}
	var version [3]int
	for i := range version {
		version[i], err = strconv.Atoi(match[i+1])
		if err != nil {
			return fmt.Errorf("could not read Podman version: %w", err)
		}
	}
	if slices.Compare(version[:], minimumVersion[:]) < 0 {
		return fmt.Errorf("Podman %s is too old. Upgrade the Podman engine to %d.%d.%d or newer", installed, minimumVersion[0], minimumVersion[1], minimumVersion[2])
	}
	return nil
}

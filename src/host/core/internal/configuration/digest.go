package configuration

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/internal/configapi"
)

// Digest binds the version, effective settings and project mount mode to
// the selected file's identity. Mutable build contents are deliberately absent.
func (c Config) Digest(version string, relay bool, containerfile string) (string, error) {
	stream, err := c.stream(version, relay, containerfile)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(stream))), nil
}

func (c Config) stream(version string, relay bool, containerfile string) (string, error) {
	var out strings.Builder
	if control.MatchString(version) || control.MatchString(containerfile) {
		return "", fmt.Errorf("refusing to hash an ASCII control character")
	}
	fmt.Fprintf(&out, "jailbox-config-digest-v2\njailbox-version\t%s\n", version)
	for _, key := range configapi.ScalarKeys {
		value, ok := c.Scalars[key]
		if !ok || control.MatchString(value) {
			return "", fmt.Errorf("invalid digest input '%s'", key)
		}
		fmt.Fprintf(&out, "scalar\t%s\t%s\n", key, value)
	}
	for _, key := range configapi.ArrayKeys {
		items, ok := c.Arrays[key]
		if !ok {
			return "", fmt.Errorf("missing digest input '%s'", key)
		}
		if arrayKinds[key] == "set" {
			items = slices.Clone(items)
			slices.Sort(items)
			items = slices.Compact(items)
		}
		fmt.Fprintf(&out, "array\t%s\t%d\n", key, len(items))
		for _, value := range items {
			if control.MatchString(value) {
				return "", fmt.Errorf("invalid digest input '%s'", key)
			}
			fmt.Fprintf(&out, "value\t%s\n", value)
		}
	}
	fmt.Fprintf(&out, "git-relay\t%t\n", relay)
	switch {
	case c.Scalars["DEV_IMAGE"] != "":
		out.WriteString("containerfile\tnone\n")
	case containerfile == "":
		out.WriteString("containerfile\tmissing\n")
	default:
		fmt.Fprintf(&out, "containerfile\tpath\t%s\n", containerfile)
	}
	return out.String(), nil
}

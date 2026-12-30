// Package gitversion compares the major and minor numbers from git --version.
package gitversion

import (
	"regexp"
	"strconv"
)

var pattern = regexp.MustCompile(`^git version ([0-9]+)\.([0-9]+)(\.|\s|$)`)

func AtLeast(output []byte, wantMajor, wantMinor int) bool {
	match := pattern.FindStringSubmatch(string(output))
	if match == nil {
		return false
	}
	major, majorErr := strconv.Atoi(match[1])
	minor, minorErr := strconv.Atoi(match[2])
	return majorErr == nil && minorErr == nil && (major > wantMajor || major == wantMajor && minor >= wantMinor)
}

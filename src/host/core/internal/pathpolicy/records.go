package pathpolicy

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// Declarations retains the original explicit paths independently of the
// resolved mount boundaries. Automatic launch inputs do not produce warnings.
type Declarations struct {
	PathPolicy
	ExplicitPaths []string
}

// ValidMountPath restricts configuration paths to the mount record grammar.
// Git history classification separately supports arbitrary filename bytes.
func ValidMountPath(path string) bool {
	return ValidPath(path) && !strings.Contains(path, ":") &&
		strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) == -1
}

// ReadPolicy reads root, ro/rw, review, anchor and hidden records defining
// ordinary policy, independent of maintenance mounts.
func ReadPolicy(input io.Reader) (Declarations, error) {
	var policy Declarations
	scanner := bufio.NewScanner(input)
	root := false
	for scanner.Scan() {
		kind, path, ok := strings.Cut(scanner.Text(), "\t")
		switch {
		case !ok:
			return policy, errors.New("invalid path policy record")
		case kind == "root" && (path == "true" || path == "false") && !root:
			policy.RootWritable, root = path == "true", true
		case kind != "root" && !ValidPath(path):
			return policy, errors.New("invalid path policy path")
		case kind == "ro":
			policy.ReadOnly = append(policy.ReadOnly, path)
		case kind == "rw":
			policy.Writable = append(policy.Writable, path)
		case kind == "review":
			policy.Review = append(policy.Review, path)
		case kind == "anchor" || kind == "automatic-anchor":
			policy.Anchors = append(policy.Anchors, path)
		case kind == "hidden":
			policy.Hidden = append(policy.Hidden, path)
		default:
			return policy, errors.New("invalid path policy record")
		}
		if kind != "root" && kind != "automatic-anchor" {
			policy.ExplicitPaths = append(policy.ExplicitPaths, path)
		}
	}
	if err := scanner.Err(); err != nil || !root {
		return policy, errors.New("incomplete path policy")
	}
	return policy, nil
}

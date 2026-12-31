package pathpolicy

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// Declarations retains the original explicit paths independently of the
// effective permissions. Automatic launch inputs do not produce warnings.
type Declarations struct {
	PathPolicy
	ExplicitPaths []string
}

// ValidConfigPath restricts configured paths to the project path grammar.
// Git history classification separately supports arbitrary filename bytes.
func ValidConfigPath(path string) bool {
	return ValidPath(path) && !strings.Contains(path, ":") &&
		strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) == -1
}

// Add keeps explicit paths in declaration order for missing-path warnings.
func (policy *Declarations) Add(kind, path string) error {
	// Keep the record limit enforced by the reader of the published rules.
	if len(kind)+1+len(path) >= bufio.MaxScanTokenSize {
		return errors.New("incomplete path policy")
	}
	if !ValidPath(path) {
		return errors.New("invalid path policy path")
	}
	switch kind {
	case "ro":
		policy.ReadOnly = append(policy.ReadOnly, path)
	case "rw":
		policy.Writable = append(policy.Writable, path)
	case "review":
		policy.Review = append(policy.Review, path)
	case "anchor", "automatic-anchor":
		policy.Anchors = append(policy.Anchors, path)
	default:
		return errors.New("invalid path policy record")
	}
	if kind != "automatic-anchor" {
		policy.ExplicitPaths = append(policy.ExplicitPaths, path)
	}
	return nil
}

// ReadPolicy reads root, ro/rw, review, and anchor records defining
// the project policy.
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
		default:
			if err := policy.Add(kind, path); err != nil {
				return policy, err
			}
		}
	}
	if err := scanner.Err(); err != nil || !root {
		return policy, errors.New("incomplete path policy")
	}
	return policy, nil
}

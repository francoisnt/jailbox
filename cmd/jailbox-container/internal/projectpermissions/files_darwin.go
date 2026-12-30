package projectpermissions

import "errors"

// The native macOS helper is built for portable checks. Sandboxes run Linux.
type worktree struct{}

func openTree(string) (worktree, error) {
	return worktree{}, errors.New("sandbox project permissions require Linux")
}

func (worktree) close()                         {}
func (worktree) setWritable(string, bool) error { return nil }

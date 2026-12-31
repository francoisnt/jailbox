package hostinputs

import (
	"errors"
	"os"
	"path/filepath"
)

const GitSetup = "Run 'git init', review what will be committed and make a first commit on the current branch."

// RequireCheckout checks the marker before asking for permissions. Core
// verifies the checkout and commit with Git.
func RequireCheckout(project string) error {
	_, err := os.Lstat(filepath.Join(project, ".git"))
	if os.IsNotExist(err) {
		return errors.New("The project must be a Git checkout. Select the checkout's top level. Starting without Git? " + GitSetup)
	}
	if err != nil {
		return errors.New("could not inspect project Git checkout; check directory permissions and Git metadata")
	}
	return nil
}

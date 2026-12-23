package resources

import (
	"errors"
	"os"

	"github.com/francoisnt/jailbox/host/core/internal/fault"
)

// A generation without its exact private receipt is never a reusable home.
// Inspect it before deciding whether a requested change of retention is safe.
func homeEligibility(dir, policy, generation, container, requested string) (string, error) {
	if policy == "corrupt" {
		return "corrupt", nil
	}
	if policy != "true" && policy != "false" {
		return "", errors.New("could not inspect home retention")
	}
	if generation != "plain" {
		if err := statePath(dir); err != nil {
			return "", err
		}
		record := dir + "/home-setup-complete"
		if !containerID.MatchString(generation) || !safeFile(dir, 0700, true) || !safeFile(record, 0600, false) || !matches(record, generation+"\n") {
			return "pending", nil
		}
	}
	if policy == "true" {
		switch container {
		case "present":
		case "absent":
			return "orphaned", nil
		default:
			return "unknown-container", nil
		}
		if requested != "true" {
			return "ephemeral", nil
		}
	} else if requested != "false" {
		return "persistent", nil
	}
	return "ok", nil
}

func removeHomeRecord(dir string) error {
	if err := statePath(dir); err != nil {
		return err
	}
	path := dir + "/home-setup-complete"
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return fault.Do("setup-record-removal", func() error { return os.RemoveAll(path) })
}

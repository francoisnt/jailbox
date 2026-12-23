//go:build jailbox_matrix

package fault

import (
	"bytes"
	"errors"
	"os"
	"strconv"
)

// The matrix serializes mutations per worker. Share its trace and FIFO rendezvous
// with operations still owned by the shell.
func Do(name string, operation func() error) error {
	if os.Getenv("CONVERGENCE_ENGINE") != "" {
		if name == "setup-record-removal" && os.Getenv("CONVERGENCE_FAIL_RECORD_REMOVAL") == "true" {
			return errors.New("injected removal failure")
		}
		if name == "setup-record-publication" {
			switch os.Getenv("SETUP_TEST_MV_FAILURE") {
			case "before":
				return errors.New("injected publication failure")
			case "after":
				if err := operation(); err != nil {
					return err
				}
				return errors.New("injected failure after publication")
			}
		}
	}
	if os.Getenv("LIFECYCLE_READONLY") == "true" {
		return errors.New("read-only observer attempted " + name)
	}
	path := os.Getenv("LIFECYCLE_EVENTS")
	if path == "" {
		return operation()
	}
	prior, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, err = f.WriteString("resource " + name + "\n")
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	if strconv.Itoa(1+bytes.Count(prior, []byte("\n"))) != os.Getenv("LIFECYCLE_FAULT_AT") {
		return operation()
	}
	failure := errors.New("matrix interruption at " + name)
	mode := os.Getenv("LIFECYCLE_FAULT_MODE")
	if mode == "before" {
		return failure
	}
	if err := operation(); err != nil {
		return err
	}
	if mode == "barrier" {
		if err := os.WriteFile(os.Getenv("LIFECYCLE_READY"), []byte("ready\n"), 0600); err != nil {
			return err
		}
		if _, err := os.ReadFile(os.Getenv("LIFECYCLE_RELEASE")); err != nil {
			return err
		}
	}
	return failure
}

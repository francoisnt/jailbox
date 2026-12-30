//go:build jailbox_matrix

package fault

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

// Target operational failures without adding discovery events.
func Inspect(kind string, names []string) error {
	if target := os.Getenv("LIFECYCLE_FAIL_HOME_INSPECT"); target != "" && kind == "volume" && slices.Contains(names, target) {
		return errors.New("matrix home inspection failure")
	}
	return nil
}

// A caller may replace or discard the operation error. Report the attempt
// directly so even an expected refusal cannot hide it from the observer.
func blocked(name string) error {
	err := fmt.Errorf("read-only observer attempted mutation: %s", name)
	fmt.Fprintln(os.Stderr, err)
	return err
}

func Stream(args []string) error {
	if os.Getenv("LIFECYCLE_READONLY") == "true" {
		if len(args) == 0 {
			return blocked("podman")
		}
		return blocked("podman " + args[0])
	}
	if len(args) > 0 && args[0] == "rm" && os.Getenv("LIFECYCLE_FAIL_REMOVE") == "true" {
		return errors.New("matrix removal failure")
	}
	return nil
}

func SSHReady() error {
	if os.Getenv("LIFECYCLE_FAIL_SSH") == "true" {
		return errors.New("SSH readiness timed out")
	}
	return nil
}

// The matrix serializes mutations per worker, including nested Git operations.
func Do(name string, operation func() error) error {
	if os.Getenv("LIFECYCLE_READONLY") == "true" {
		return blocked(name)
	}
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
	path := os.Getenv("LIFECYCLE_EVENTS")
	if path == "" {
		return operation()
	}
	if name == "setup-execution" {
		run := operation
		operation = func() error {
			return timedSetup(path, run)
		}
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

func timedSetup(path string, run func() error) error {
	times, err := os.OpenFile(path+".setup-times", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer times.Close()
	if _, err = fmt.Fprintf(times, "setup-start|%.6f\n", float64(time.Now().UnixMicro())/1e6); err != nil {
		return err
	}
	err = run()
	status := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		status = exit.ExitCode()
	} else if err != nil {
		status = 1
	}
	_, writeErr := fmt.Fprintf(times, "setup-end|%.6f|%d\n", float64(time.Now().UnixMicro())/1e6, status)
	return errors.Join(err, writeErr)
}

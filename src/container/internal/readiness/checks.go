// Package readiness runs consecutive checks in the same sandbox SSH session.
package readiness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/francoisnt/jailbox/container/internal/forwardclient"
	"github.com/francoisnt/jailbox/internal/readiness"
)

func Serve(input io.Reader, output, diagnostics io.Writer) error {
	request, err := io.ReadAll(io.LimitReader(input, readiness.ArgumentLimit+1))
	if err != nil || len(request) > readiness.ArgumentLimit {
		return errors.New("could not read readiness request")
	}
	var checks []readiness.Check
	if err := json.Unmarshal(request, &checks); err != nil || len(checks) == 0 || len(checks) > readiness.MaxChecks {
		return errors.New("invalid readiness request")
	}
	for _, check := range checks {
		result := run(check, diagnostics)
		if err := readiness.WriteRecord(output, result); err != nil {
			return err
		}
		if !readiness.Passed(result) {
			break
		}
	}
	return nil
}

func run(check readiness.Check, diagnostics io.Writer) readiness.Result {
	args := make([]string, len(check.Args))
	for i, arg := range check.Args {
		args[i] = string(arg)
	}
	result := readiness.Result{Kind: check.Kind, Exit: 2}
	var command []string
	switch check.Kind {
	case "proof":
		if len(args) != 1 {
			return result
		}
		var response bytes.Buffer
		if err := forwardclient.Probe(args[0], &response); err != nil {
			fmt.Fprintln(diagnostics, "Error:", err)
			result.Exit = 1
			return result
		}
		result.Exit, result.Output = 0, response.Bytes()
		return result
	case "lookup", "login-lookup":
		flags := "-c"
		if check.Kind == "login-lookup" {
			flags = "-lc"
		}
		command = append([]string{"/bin/bash", flags, readiness.LookupShell, "bash"}, args...)
	case "session":
		command = append([]string{"bash", "-s", "--"}, args...)
	case "denial":
		if len(args) != 3 || (args[2] != "3" && args[2] != "8") {
			return result
		}
		command = []string{"curl", "-q", "--noproxy", "", "--proxy", args[0], "--silent", "--show-error",
			"--connect-timeout", "3", "--max-time", args[2], "--output", "/dev/null", "--write-out", "%{http_code}", "http://" + args[1] + "/"}
	case "downloader":
		if !(len(args) == 1 && args[0] == "check-disable" || len(args) == 2 && args[0] == "check-enable") {
			return result
		}
		command = append([]string{"jailbox-manage-proxy"}, args...)
	case "upstream":
		if len(args) != 2 {
			return result
		}
		command = []string{"curl", "-q", "--noproxy", "", "--proxy", args[0], "-fsS",
			"--connect-timeout", "3", "--max-time", "8", "https://" + args[1] + "/"}
	default:
		return result
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Stderr = diagnostics
	captured := readiness.Buffer{Limit: readiness.OutputLimit}
	switch check.Kind {
	case "session", "denial":
		cmd.Stdout = &captured
	case "upstream":
		cmd.Stdout = io.Discard
	default:
		cmd.Stdout = diagnostics
	}
	if check.Kind == "session" {
		cmd.Stdin = bytes.NewReader(check.Input)
	}
	err := cmd.Run()
	result.Exit = 0
	var exit *exec.ExitError
	switch {
	case captured.Extra:
		result.Exit = 1
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		result.Exit = exit.ExitCode()
	case err != nil:
		result.Exit = 1
		fmt.Fprintln(diagnostics, "Error:", err)
	}
	result.Output = captured.Bytes()
	return result
}

// Diagnostics use SSH stderr. Output used as evidence is carried in its
// check's record on stdout.
func Run() error { return Serve(os.Stdin, os.Stdout, os.Stderr) }

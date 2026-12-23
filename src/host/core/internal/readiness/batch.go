// Package readiness runs and validates one bounded SSH readiness batch.
package readiness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/fault"
	"github.com/francoisnt/jailbox/internal/readiness"
)

var version = regexp.MustCompile(`^(dev|[0-9]+\.[0-9]+\.[0-9]+)$`)

type batch struct {
	checks   []readiness.Check
	expected string
	label    string
}

func request(args []string) (batch, error) {
	var b batch
	for len(args) >= 2 && len(b.checks) < readiness.MaxChecks {
		kind := args[0]
		count, err := strconv.Atoi(args[1])
		args = args[2:]
		if err != nil || count < 0 || count > len(args) {
			break
		}
		values := args[:count]
		args = args[count:]
		c := readiness.Check{Kind: kind}
		switch kind {
		case "proof":
			if count != 2 {
				return b, errors.New("invalid forwarding readiness arguments")
			}
			b.expected = values[1]
			b.label = "forwarding"
			values = values[:1]
		case "session":
			if count < 8 || (values[1] != "full" && values[1] != "mounts" && values[1] != "launch") {
				return b, errors.New("invalid session readiness arguments")
			}
			info, err := os.Stat(values[0])
			if err == nil && info.Mode().IsRegular() {
				c.Input, err = os.ReadFile(values[0])
			}
			if err != nil || len(c.Input) == 0 {
				return b, errors.New("local-session-payload")
			}
			b.label = values[1]
			if b.label == "launch" && len(b.checks) != 0 {
				return b, errors.New("launch write probes must be the first readiness check")
			}
			values = values[1:]
		case "upstream":
			if len(args) != 0 {
				return b, errors.New("upstream availability must be the final readiness check")
			}
		case "denial", "downloader":
		default:
			return b, errors.New("unknown readiness check")
		}
		for _, value := range values {
			c.Args = append(c.Args, []byte(value))
		}
		b.checks = append(b.checks, c)
	}
	if len(args) != 0 || len(b.checks) == 0 {
		return b, errors.New("invalid readiness batch arguments")
	}
	if b.label == "" {
		b.label = b.checks[0].Kind
	}
	return b, nil
}

type failure struct {
	kind  string
	error string
}

func transcriptFailure(kind string, status int) failure {
	if status != 0 {
		return failure{kind, "transport " + strconv.Itoa(status)}
	}
	return failure{kind, "invalid"}
}

// Check in order. Except for advisory upstream availability, a failed check
// can end the transcript early only if it has a clean end and SSH succeeds.
func evaluate(b batch, transcript []byte, overflow bool, status int) failure {
	var last string
	for _, check := range b.checks {
		kind := check.Kind
		last = kind
		line, remaining, ok := bytes.Cut(transcript, []byte("\n"))
		var record readiness.Result
		valid := ok && readiness.DecodeRecord(line, &record) && record.Kind == kind
		if kind == "upstream" {
			switch {
			case overflow:
				return failure{kind, "invalid"}
			case !valid && len(transcript) == 0 && status != 0:
				return failure{kind, "unavailable"}
			case !valid || len(remaining) != 0:
				return failure{kind, "invalid"}
			case status != 0 || !readiness.Passed(record):
				return failure{kind, "unavailable"}
			default:
				return failure{}
			}
		}
		if !valid {
			return transcriptFailure(kind, status)
		}
		transcript = remaining
		if kind == "proof" && record.Exit == 0 && string(record.Output) != b.expected+"\n" {
			return failure{kind, "invalid"}
		}
		if !readiness.Passed(record) {
			if len(transcript) != 0 || overflow || status != 0 {
				return transcriptFailure(kind, status)
			}
			if record.Exit != 0 {
				return failure{kind, "exit " + strconv.Itoa(record.Exit)}
			}
			if kind == "session" {
				if token, ok := strings.CutSuffix(string(record.Output), "\n"); ok && validSessionToken(token) {
					return failure{kind, "check " + token}
				}
				return failure{kind, "invalid"}
			}
			if kind == "denial" {
				return failure{kind, "policy"}
			}
			return failure{kind, "invalid"}
		}
	}
	if len(transcript) != 0 || overflow || status != 0 {
		return transcriptFailure(last, status)
	}
	return failure{}
}

func validSessionToken(token string) bool {
	switch token {
	case "identity", "authorized-keys", "project-write", "lane-write", "hidden-mask", "lane-mount",
		"probe-cleanup", "sockets", "hardening", "proxy-env", "direct-route":
		return true
	}
	index, ok := strings.CutPrefix(token, "mount:")
	if !ok || len(index) > 9 {
		return false
	}
	n, err := strconv.Atoi(index)
	return err == nil && n >= 0 && strconv.Itoa(n) == index
}

func Run(ctx context.Context, release string, args []string, output, stderr io.Writer) error {
	return run(ctx, release, args, output, stderr, (*exec.Cmd).Run)
}

func run(ctx context.Context, release string, args []string, output, stderr io.Writer, execute func(*exec.Cmd) error) error {
	if len(args) < 4 || !version.MatchString(release) {
		return errors.New("invalid readiness invocation")
	}
	b, err := request(args[2:])
	localPayloadFailed := err != nil && err.Error() == "local-session-payload"
	if err != nil && !localPayloadFailed {
		return err
	}
	if localPayloadFailed && len(b.checks) == 0 {
		_, err = fmt.Fprintln(output, "session local")
		return err
	}
	input, err := json.Marshal(b.checks)
	if err != nil || len(input) > readiness.ArgumentLimit {
		return errors.New("could not encode readiness request")
	}
	interval := "3"
	if b.checks[0].Kind == "proof" {
		interval = "2"
	}
	cmd := exec.CommandContext(ctx, "ssh", "-F", args[0], "-T", "-o", "ConnectTimeout=3",
		"-o", "ServerAliveInterval="+interval, "-o", "ServerAliveCountMax=2", args[1],
		"/usr/local/lib/jailbox/jailbox-container "+release+" readiness "+b.label)
	cmd.Stdin = bytes.NewReader(input)
	cmd.Stderr = stderr
	transcript := readiness.Buffer{Limit: readiness.MaxChecks * (2*readiness.OutputLimit + 256)}
	cmd.Stdout = &transcript
	if b.label == "launch" {
		err = fault.Do("launch-write-probes", func() error { return execute(cmd) })
	} else {
		err = execute(cmd)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	status := 0
	if err != nil {
		var exit *exec.ExitError
		status = 255
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			status = exit.ExitCode()
		}
	}
	failure := evaluate(b, transcript.Bytes(), transcript.Extra, status)
	if failure.kind == "" && localPayloadFailed {
		_, err = fmt.Fprintln(output, "session local")
	} else if failure.kind == "" {
		_, err = fmt.Fprintln(output, "ok")
	} else {
		_, err = fmt.Fprintln(output, failure.kind, failure.error)
	}
	return err
}

// Package readiness runs and validates one bounded SSH readiness batch.
package readiness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/internal/readiness"
)

var version = regexp.MustCompile(`^(dev|[0-9]+\.[0-9]+\.[0-9]+)$`)

type Target struct{ Config, Host, Release string }
type Proof struct{ Challenge, Expected string }
type Mask struct{ Kind, Path string }

type Session struct {
	Mode, Remote, Proxy       string
	Writable                  bool
	Write, Required, Optional []string
	Hidden                    []Mask
}
type Batch struct {
	checks          []readiness.Check
	expected, label string
}

func (b *Batch) add(kind string, values ...string) {
	c := readiness.Check{Kind: kind}
	for _, value := range values {
		c.Args = append(c.Args, []byte(value))
	}
	b.checks = append(b.checks, c)
}

func (b *Batch) Proof(p Proof) {
	b.expected = p.Expected
	b.label = "forwarding"
	b.add("proof", p.Challenge)
}

func (b *Batch) Session(s Session) error {
	b.label = s.Mode
	switch s.Mode {
	case "full", "mounts":
	case "reuse":
		// Reuse reports image warnings on up with attachment's read-only wire checks.
		s.Mode = "full"
	case "launch":
		if len(b.checks) != 0 {
			return errors.New("launch write probes must be the first readiness check")
		}
	default:
		return errors.New("invalid session readiness arguments")
	}
	values := []string{s.Mode, s.Remote, s.Proxy, strconv.FormatBool(s.Writable), strconv.Itoa(len(s.Write)), strconv.Itoa(2 * len(s.Hidden)), strconv.Itoa(len(s.Required))}
	values = append(values, s.Write...)
	for _, m := range s.Hidden {
		values = append(values, m.Kind, m.Path)
	}
	values = append(values, s.Required...)
	b.add("session", append(values, s.Optional...)...)
	return nil
}

func (b *Batch) Downloader(url string) {
	if url == "" {
		b.add("downloader", "check-disable")
	} else {
		b.add("downloader", "check-enable", url)
	}
}

func (b *Batch) Denial(url, host, timeout string) { b.add("denial", url, host, timeout) }
func (b *Batch) Upstream(url, host string)        { b.add("upstream", url, host) }

type Failure struct {
	Kind, Reason string
	Status       int
	Token        string
}

func transcriptFailure(kind string, status int) Failure {
	if status != 0 {
		return Failure{Kind: kind, Reason: "transport", Status: status}
	}
	return Failure{Kind: kind, Reason: "invalid"}
}

// Check in order. Except for advisory upstream availability, a failed check
// can end the transcript early only if it has a clean end and SSH succeeds.
func evaluate(b Batch, transcript []byte, overflow bool, status int) Failure {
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
				return Failure{Kind: kind, Reason: "invalid"}
			case !valid && len(transcript) == 0 && status != 0:
				return Failure{Kind: kind, Reason: "unavailable"}
			case !valid || len(remaining) != 0:
				return Failure{Kind: kind, Reason: "invalid"}
			case status != 0 || !readiness.Passed(record):
				return Failure{Kind: kind, Reason: "unavailable"}
			default:
				return Failure{}
			}
		}
		if !valid {
			return transcriptFailure(kind, status)
		}
		transcript = remaining
		if kind == "proof" && record.Exit == 0 && string(record.Output) != b.expected+"\n" {
			return Failure{Kind: kind, Reason: "invalid"}
		}
		if !readiness.Passed(record) {
			if len(transcript) != 0 || overflow || status != 0 {
				return transcriptFailure(kind, status)
			}
			if record.Exit != 0 {
				return Failure{Kind: kind, Reason: "exit", Status: record.Exit}
			}
			if kind == "session" {
				if token, ok := strings.CutSuffix(string(record.Output), "\n"); ok && validSessionToken(token) {
					return Failure{Kind: kind, Reason: "check", Token: token}
				}
				return Failure{Kind: kind, Reason: "invalid"}
			}
			if kind == "denial" {
				return Failure{Kind: kind, Reason: "policy"}
			}
			return Failure{Kind: kind, Reason: "invalid"}
		}
	}
	if len(transcript) != 0 || overflow || status != 0 {
		return transcriptFailure(last, status)
	}
	return Failure{}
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

func (b Batch) Run(ctx context.Context, target Target, stderr io.Writer, execute func(*exec.Cmd) error) (Failure, error) {
	if len(b.checks) == 0 || len(b.checks) > readiness.MaxChecks || !version.MatchString(target.Release) {
		return Failure{}, errors.New("invalid readiness invocation")
	}
	for _, c := range b.checks[:len(b.checks)-1] {
		if c.Kind == "upstream" {
			return Failure{}, errors.New("upstream availability must be the final readiness check")
		}
	}
	if b.label == "" {
		b.label = b.checks[0].Kind
	}
	input, err := json.Marshal(b.checks)
	if err != nil || len(input) > readiness.ArgumentLimit {
		return Failure{}, errors.New("could not encode readiness request")
	}
	interval := "3"
	if b.checks[0].Kind == "proof" {
		interval = "2"
	}
	cmd := exec.CommandContext(ctx, "ssh", "-F", target.Config, "-T", "-o", "ConnectTimeout=3",
		"-o", "ServerAliveInterval="+interval, "-o", "ServerAliveCountMax=2", target.Host,
		"/usr/local/lib/jailbox/jailbox-container "+target.Release+" readiness "+b.label)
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
		return Failure{}, ctx.Err()
	}
	status := 0
	if err != nil {
		var exit *exec.ExitError
		status = 255
		if errors.As(err, &exit) && exit.ExitCode() >= 0 {
			status = exit.ExitCode()
		}
	}
	return evaluate(b, transcript.Bytes(), transcript.Extra, status), nil
}

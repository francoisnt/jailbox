package resources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
)

type LocalProblem string

func (e LocalProblem) Error() string { return string(e) }

var ErrProof = errors.New("forwarding proof failed")

func (o operations) Batch(ctx context.Context, target readiness.Target, b readiness.Batch, diagnostic io.Writer) error {
	result, err := b.Run(ctx, target, diagnostic, o.execute)
	if err != nil {
		return err
	}
	if result.Kind != "" {
		return errors.New("validation failed")
	}
	return nil
}

type Session struct {
	Mode, Remote, Proxy string
	Proof               *readiness.Proof
}

func (o operations) Session(ctx context.Context, target readiness.Target, s Session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	check := readiness.Session{Mode: s.Mode, Remote: s.Remote, Proxy: s.Proxy}
	var b readiness.Batch
	if s.Proof != nil {
		b.Proof(*s.Proof)
	}
	if err := b.Session(check); err != nil {
		return err
	}
	result, err := b.Run(ctx, target, o.diagnostic, o.execute)
	if err != nil {
		return err
	}
	return sessionResult(result)
}

func sessionResult(result readiness.Failure) error {
	switch result.Kind {
	case "":
		return nil
	case "proof":
		return ErrProof
	case "session":
		if result.Reason == "exit" || result.Reason == "transport" {
			return compatibility.Refusal(fmt.Sprintf("SSH validation command failed (exit %d; transport or remote execution error)", result.Status))
		}
	}
	switch result.Token {
	case "identity":
		return compatibility.Refusal("live SSH user differs from managed identity")
	case "authorized-keys":
		return compatibility.Refusal("authorized_keys is unavailable")
	case "project-write":
		return LocalProblem("managed user cannot write the sandbox clone; check clone ownership and permissions")
	case "portal-mount":
		return compatibility.Refusal("writable mount '/portal' could not be established")
	case "root-mount":
		return compatibility.Refusal("read-only mount '/' could not be established")
	case "sockets":
		return compatibility.Refusal("runtime socket isolation could not be established")
	case "hardening":
		return compatibility.Refusal("live process hardening could not be established")
	case "proxy-env":
		return compatibility.Refusal("live SSH proxy settings differ from policy")
	case "direct-route":
		return compatibility.Refusal("direct-route isolation could not be established")
	}
	return compatibility.Refusal("invalid SSH validation response: expected one result; check shell startup files for unexpected output")
}

type Egress struct {
	Launch     bool
	State, URL string
	Allowed    []string
}

func (o operations) Egress(ctx context.Context, target readiness.Target, e Egress) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	state, url, allowed := e.State, e.URL, e.Allowed
	if !validURL(url) || len(allowed) == 0 {
		return invalid
	}
	timeout, attempts := "8", 1
	if state != "running" {
		timeout, attempts = "3", 16
	}
	denied := deniedHost(allowed)
	upstream := strings.TrimPrefix(allowed[0], "*.")
	for i := 1; i <= attempts; i++ {
		var b readiness.Batch
		b.Denial(url, denied, timeout)
		if e.Launch {
			b.Upstream(url, upstream)
		}
		result, err := b.Run(ctx, target, o.diagnostic, o.execute)
		if err != nil {
			return err
		}
		switch {
		case result.Kind == "":
			return nil
		case result.Kind == "denial" && result.Reason == "policy":
			return compatibility.Refusal("proxy allowed a host outside the allowlist")
		case result.Kind == "upstream" && result.Reason == "unavailable":
			fmt.Fprintf(o.diagnostic, "Warning: upstream availability for %s was not verified; local proxy policy/readiness checks passed.\n", upstream)
			return nil
		case result.Kind == "upstream" && result.Reason == "invalid":
			return compatibility.Refusal("invalid SSH response for upstream availability check")
		case result.Kind == "denial" && result.Reason == "exit" && (result.Status == 7 || result.Status == 28):
			// A recreated proxy may have a new MAC. Retry only connectivity failures.
			if i < attempts {
				fmt.Fprintf(o.diagnostic, "Waiting for development-to-proxy connectivity (%d/%d)...\n", i, attempts)
				if err := o.pause(ctx, time.Second); err != nil {
					return err
				}
				continue
			}
		}
		break
	}
	return compatibility.Refusal("proxy transport failed; policy denial is unverified")
}

package resources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

type LocalProblem string

func (e LocalProblem) Error() string { return string(e) }

type StaleDownloader string

func (e StaleDownloader) Error() string { return string(e) }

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
	Mode, Remote, Proxy     string
	Source, Project         string
	Setup                   hostinputs.SetupScripts
	Writable, CheckDisabled bool
	Write, Hidden, ReadOnly []string
	Proof                   *readiness.Proof
}

func (o operations) Session(ctx context.Context, target readiness.Target, s Session) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	check := readiness.Session{Mode: s.Mode, Remote: s.Remote, Proxy: s.Proxy, Writable: s.Writable, Required: []string{"/"}}
	if !s.Writable {
		check.Required = append(check.Required, s.Remote)
	}
	for _, path := range s.Write {
		check.Write = append(check.Write, s.Remote+"/"+path)
	}
	for _, path := range s.Hidden {
		kind := "special"
		if info, err := os.Stat(s.Source + "/" + path); err == nil {
			if info.IsDir() {
				kind = "directory"
			} else if info.Mode().IsRegular() {
				kind = "file"
			}
		}

		check.Hidden = append(check.Hidden, readiness.Mask{Kind: kind, Path: s.Remote + "/" + path})
	}
	for _, path := range s.ReadOnly {
		dst := s.Remote + "/" + path
		// Only a genuinely missing setup input may be absent during read-only checks.
		if (s.Mode == "full" || s.Mode == "reuse") && (path == s.Setup.Recipient || path == s.Setup.Provider) {
			if _, err := os.Lstat(s.Project + "/" + path); errors.Is(err, os.ErrNotExist) {
				check.Optional = append(check.Optional, dst)
				continue
			}
		}
		check.Required = append(check.Required, dst)
	}
	var b readiness.Batch
	if s.Proof != nil {
		b.Proof(*s.Proof)
	}
	if err := b.Session(check); err != nil {
		return err
	}
	if s.CheckDisabled {
		b.Downloader("")
	}
	result, err := b.Run(ctx, target, o.diagnostic, o.execute)
	if err != nil {
		return err
	}
	return sessionResult(result, append(check.Required, check.Optional...))
}

func sessionResult(result readiness.Failure, paths []string) error {
	switch result.Kind {
	case "":
		return nil
	case "proof":
		return ErrProof
	case "downloader":
		return StaleDownloader("stale managed downloader settings remain")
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
		return LocalProblem("managed user cannot write the project; correct host project ownership and permissions before retrying")
	case "lane-write":
		return LocalProblem("managed user cannot write a declared writable lane; correct host ownership and permissions before retrying")
	case "hidden-mask":
		return compatibility.Refusal("hidden path mask differs from policy")
	case "lane-mount":
		return compatibility.Refusal("writable lane mount differs from policy")
	case "probe-cleanup":
		return LocalProblem("could not remove writable-lane readiness marker")
	case "sockets":
		return compatibility.Refusal("runtime socket isolation could not be established")
	case "hardening":
		return compatibility.Refusal("live process hardening could not be established")
	case "proxy-env":
		return compatibility.Refusal("live SSH proxy settings differ from policy")
	case "direct-route":
		return compatibility.Refusal("direct-route isolation could not be established")
	}
	if index, ok := strings.CutPrefix(result.Token, "mount:"); ok {
		n, err := strconv.Atoi(index)
		if err == nil && n >= 0 && n < len(paths) {
			return compatibility.Refusal(fmt.Sprintf("read-only mount '%s' could not be established", paths[n]))
		}
	}
	return compatibility.Refusal("invalid SSH validation response: expected one result; check shell startup files for unexpected output")
}

type Egress struct {
	Phase, State, URL string
	Allowed           []string
}

func (o operations) Egress(ctx context.Context, target readiness.Target, e Egress) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	phase, state, url, allowed := e.Phase, e.State, e.URL, e.Allowed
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
		if phase == "launch" && i == 1 {
			b.Downloader(url)
		}
		b.Denial(url, denied, timeout)
		switch phase {
		case "launch":
			b.Upstream(url, upstream)
		case "attach":
			b.Downloader(url)
		}
		result, err := b.Run(ctx, target, o.diagnostic, o.execute)
		if err != nil {
			return err
		}
		if result.Kind == "downloader" {
			return StaleDownloader("managed downloader settings are not synchronized")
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

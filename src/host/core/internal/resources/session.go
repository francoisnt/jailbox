package resources

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/readiness"
)

func (o operations) Batch(ctx context.Context, release string, args []string) (string, error) {
	var result strings.Builder
	if err := readiness.Run(ctx, release, args, &result, o.diagnostic, o.execute); err != nil {
		return "", err
	}
	return strings.TrimSuffix(result.String(), "\n"), nil
}

func (o operations) session(ctx context.Context, release string, a []string) error {
	if len(a) < 13 {
		return invalid
	}
	payload, mode, remote, proxy, root, source, project, setup, provider := a[2], a[3], a[4], a[5], a[6], a[7], a[8], a[9], a[10]
	paths := []string{"/"}
	if root == "false" {
		paths = append(paths, remote)
	}
	var write, hidden, missing []string
	args := a[11:]
	for i := 0; i < 3; i++ {
		if len(args) == 0 {
			return invalid
		}
		n, err := strconv.Atoi(args[0])
		if err != nil || n < 0 || n >= len(args) {
			return invalid
		}
		for _, path := range args[1 : 1+n] {
			dst := remote + "/" + path
			switch i {
			case 0:
				write = append(write, dst)
			case 1:
				kind := "special"
				if info, err := os.Stat(source + "/" + path); err == nil {
					if info.IsDir() {
						kind = "directory"
					} else if info.Mode().IsRegular() {
						kind = "file"
					}
				}
				hidden = append(hidden, kind, dst)
			case 2:
				// A host rename can move a direct bind. Only a genuinely missing
				// setup input may be absent during a read-only attachment.
				if mode == "full" && (path == setup || path == provider) {
					if _, err := os.Lstat(project + "/" + path); errors.Is(err, os.ErrNotExist) {
						missing = append(missing, dst)
						continue
					}
				}
				paths = append(paths, dst)
			}
		}
		args = args[1+n:]
	}
	steps := []string{a[0], a[1]}
	if len(args) >= 4 && args[0] == "proof" {
		steps = append(steps, args[:4]...)
		args = args[4:]
	}
	required := strconv.Itoa(len(paths))
	paths = append(paths, missing...)
	steps = append(steps, "session", strconv.Itoa(8+len(write)+len(hidden)+len(paths)), payload, mode, remote, proxy, root, strconv.Itoa(len(write)), strconv.Itoa(len(hidden)), required)
	steps = append(steps, write...)
	steps = append(steps, hidden...)
	steps = append(steps, paths...)
	steps = append(steps, args...)
	result, err := o.Batch(ctx, release, steps)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(o.out, sessionResult(result, paths))
	return err
}
func sessionResult(result string, paths []string) string {
	switch result {
	case "ok":
		return "ok"
	case "session local":
		return "local could not read local validation payload; repair the jailbox installation before retrying"
	case "session check identity":
		return "refuse live SSH user differs from managed identity"
	case "session check authorized-keys":
		return "refuse authorized_keys is unavailable"
	case "session check project-write":
		return "local managed user cannot write the project; correct host project ownership and permissions before retrying"
	case "session check lane-write":
		return "local managed user cannot write a declared writable lane; correct host ownership and permissions before retrying"
	case "session check hidden-mask":
		return "refuse hidden path mask differs from policy"
	case "session check lane-mount":
		return "refuse writable lane mount differs from policy"
	case "session check probe-cleanup":
		return "local could not remove writable-lane readiness marker"
	case "session check sockets":
		return "refuse runtime socket isolation could not be established"
	case "session check hardening":
		return "refuse live process hardening could not be established"
	case "session check proxy-env":
		return "refuse live SSH proxy settings differ from policy"
	case "session check direct-route":
		return "refuse direct-route isolation could not be established"
	}
	switch {
	case strings.HasPrefix(result, "proof "):
		return "proof"
	case strings.HasPrefix(result, "downloader "):
		return "downloader stale managed downloader settings remain"
	case strings.HasPrefix(result, "session exit "), strings.HasPrefix(result, "session transport "):
		return "refuse SSH validation command failed (exit " + result[strings.LastIndexByte(result, ' ')+1:] + "; transport or remote execution error)"
	case strings.HasPrefix(result, "session check mount:"):
		n, err := strconv.Atoi(strings.TrimPrefix(result, "session check mount:"))
		if err == nil && n >= 0 && n < len(paths) {
			return fmt.Sprintf("refuse read-only mount '%s' could not be established", paths[n])
		}
	}
	return "refuse invalid SSH validation response: expected one result; check shell startup files for unexpected output"
}

func (o operations) egress(ctx context.Context, release string, a []string) (string, error) {
	phase, state, url, allowed := a[2], a[3], a[4], a[5:]
	if !validURL(url) {
		return "", invalid
	}
	timeout, attempts := "8", 1
	if state != "running" {
		timeout, attempts = "3", 16
	}
	denied := deniedHost(allowed)
	for i := 1; i <= attempts; i++ {
		steps := []string{a[0], a[1]}
		if phase == "launch" && i == 1 {
			steps = append(steps, "downloader", "2", "check-enable", url)
		}
		steps = append(steps, "denial", "3", url, denied, timeout)
		switch phase {
		case "launch":
			steps = append(steps, "upstream", "2", url, allowed[0])
		case "attach":
			steps = append(steps, "downloader", "2", "check-enable", url)
		}
		result, err := o.Batch(ctx, release, steps)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(result, "downloader ") {
			return "downloader managed downloader settings are not synchronized", nil
		}
		switch result {
		case "ok":
			return "ok", nil
		case "denial policy":
			return "refuse proxy allowed a host outside the allowlist", nil
		case "upstream unavailable":
			fmt.Fprintf(o.diagnostic, "Warning: upstream availability for %s was not verified; local proxy policy/readiness checks passed.\n", allowed[0])
			return "ok", nil
		case "upstream invalid":
			return "refuse invalid SSH response for upstream availability check", nil
		case "denial exit 7", "denial exit 28":
			// A recreated proxy may have a new MAC. Retry only connectivity failures.
			if i < attempts {
				fmt.Fprintf(o.diagnostic, "Waiting for development-to-proxy connectivity (%d/%d)...\n", i, attempts)
				if err := o.pause(ctx); err != nil {
					return "", err
				}
				continue
			}
		}
		break
	}
	return "refuse proxy transport failed; policy denial is unverified", nil
}

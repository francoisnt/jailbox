package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/configapi"
)

type connection map[string]string

var fieldName = regexp.MustCompile("^[a-z][a-z0-9_]*$")
var requiredFields = configapi.Public.Outputs["connection-info"].Fields

func parseConnection(data string) (connection, error) {
	parsed := connection{}
	seen := map[string]bool{}
	for data != "" {
		record, rest, ok := strings.Cut(data, "\x00")
		if !ok {
			return nil, errors.New("unterminated record")
		}
		data = rest
		k, v, ok := strings.Cut(record, "\t")
		if !ok || !fieldName.MatchString(k) || seen[k] {
			return nil, errors.New("missing separator, invalid or duplicate field")
		}
		seen[k] = true
		if len(parsed) == len(requiredFields) {
			continue
		}
		field := requiredFields[len(parsed)]
		if k != field.Name {
			return nil, errors.New("missing or reordered required field")
		}
		if control.MatchString(v) || !regexp.MustCompile(field.Type).MatchString(v) {
			return nil, fmt.Errorf("invalid '%s' value", k)
		}
		if k == "proxy_url" && v != "" {
			for _, octet := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(v, "http://"), ":"+configapi.ProxyPort), ".") {
				if _, err := strconv.ParseUint(octet, 10, 8); err != nil {
					return nil, errors.New("invalid proxy address")
				}
			}
		}
		parsed[k] = v
	}
	if len(parsed) != len(requiredFields) {
		return nil, errors.New("missing required field")
	}
	return parsed, nil
}

func summary(p policy, c connection, hosts []string) string {
	var b strings.Builder
	programs := "false"
	if c["git_relay"] == "off" {
		fmt.Fprintln(&b, "Workspace is a direct mount. Edits to writable files change the host checkout immediately. Git publication is outside the relay.")
		if p.get("WRITABLE_PATHS") != "" {
			fmt.Fprintln(&b, "Host writes are limited to configured writable paths, subject to path protections.")
		}
	} else {
		programs = p.get("GIT_RELAY_PROJECT_CONFIG")
		fmt.Fprintln(&b, "Workspace is an independent Git clone. Edits stay separate from host files.")
		if c["git_relay"] == "hold" {
			fmt.Fprintln(&b, "Git relay holds pushes for host publication.")
		} else {
			extra := p.get("GIT_RELAY_ALLOW")
			if extra == "" {
				extra = "none"
			}
			fmt.Fprintf(&b, "Direct Git pushes are allowed subject to publication checks. Extra permissions %s. %s\n", extra, directWarning)
		}
		fmt.Fprintln(&b, "Git relay transfers use host networking outside sandbox filtering.")
	}
	if c["proxy_url"] == "" {
		fmt.Fprintln(&b, "Networking is unrestricted. Sandbox programs can send data to the internet.")
	} else {
		fmt.Fprintln(&b, "HTTP (80) and HTTPS (443) are limited to", strings.Join(hosts, " "))
		fmt.Fprintln(&b, "Names are exact. A leading *. includes the name and all its subdomains.")
	}
	provider := p.get("SETUP_INPUT_SCRIPT")
	if provider == "" {
		provider = "none"
	}
	fmt.Fprintf(&b, "Host execution — setup input %q, repository Git programs %s.\n", provider, programs)
	if c["ephemeral_home"] == "true" {
		fmt.Fprintln(&b, "Home is ephemeral and deleted on stop.")
	} else {
		fmt.Fprintln(&b, "Home is persistent and kept on stop.")
	}
	return b.String()
}

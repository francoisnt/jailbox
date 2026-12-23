package main

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

type connection map[string]string

var fieldName = regexp.MustCompile("^[a-z][a-z0-9_]*$")
var requiredFields = []struct{ name, pattern string }{
	{"ssh_config", "^/.+$"}, {"ssh_host", "^[a-zA-Z0-9][a-zA-Z0-9._-]*$"},
	{"remote_path", "^/.+$"}, {"project_id", "^[0-9a-f]{12}$"},
	{"proxy_url", "^(http://([0-9]{1,3}[.]){3}[0-9]{1,3}:8888)?$"},
	{"git_relay", "^(hold|direct|off)$"}, {"ephemeral_home", "^(true|false)$"},
}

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
		if k != field.name {
			return nil, errors.New("missing or reordered required field")
		}
		if control.MatchString(v) || !regexp.MustCompile(field.pattern).MatchString(v) {
			return nil, fmt.Errorf("invalid '%s' value", k)
		}
		if k == "proxy_url" && v != "" {
			for _, octet := range strings.Split(strings.TrimSuffix(strings.TrimPrefix(v, "http://"), ":8888"), ".") {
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
			fmt.Fprintf(&b, "Direct Git pushes are allowed subject to publication checks. Extra permissions %s.\n", extra)
		}
		fmt.Fprintln(&b, "Git relay transfers use host networking outside sandbox filtering.")
	}
	if c["proxy_url"] == "" {
		fmt.Fprintln(&b, "Networking is unrestricted. Sandbox programs can send data to the internet.")
	} else {
		fmt.Fprintln(&b, "HTTP(S) is limited to", strings.Join(hosts, " "))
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

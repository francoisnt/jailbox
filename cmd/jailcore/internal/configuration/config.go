// Package configuration interprets the machine environment without reading
// project configuration files or evaluating any value as shell syntax.
package configuration

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

type Config struct {
	Scalars map[string]string
	Arrays  map[string][]string
}

// Allow lists are sets. Every path declaration retains order and repetitions
// in the digest, independently of the effective mount boundaries.
var arrayKinds = map[string]string{
	"EGRESS_ALLOW": "set", "GIT_RELAY_ALLOW": "set",
	"READONLY_PATHS": "ro", "WRITABLE_PATHS": "rw", "HIDDEN_PATHS": "hidden",
	"REVIEW_REQUIRED_PATHS": "review", "PROTECTION_ANCHORS": "anchor",
}

func checkKinds() error {
	for _, key := range configapi.ArrayKeys {
		switch arrayKinds[key] {
		case "ro", "rw", "review", "anchor", "hidden", "set":
		default:
			return fmt.Errorf("missing or invalid configuration array mapping for '%s'", key)
		}
	}
	if len(arrayKinds) != len(configapi.ArrayKeys) {
		return errors.New("undeclared configuration array mapping")
	}
	return nil
}

const prefix = "JAILBOX_CONFIG_"

var indexPattern = regexp.MustCompile("^(0|[1-9][0-9]*)$")
var control = regexp.MustCompile("[\\x00-\\x1f\\x7f]")
var hostname = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)+$`)

// tinyproxy uses inet_aton for Upstream rules. Its numeric matcher can
// compare uninitialized bytes for a nonnumeric destination. Keep all
// dotted address forms, including abbreviated and hex, out of these rules.
const addressPart = `([0-9]+|0[xX][0-9a-fA-F]+)`

var addressLike = regexp.MustCompile(`^` + addressPart + `(\.` + addressPart + `){1,3}$`)

func Load(env []string) (Config, error) {
	if err := checkKinds(); err != nil {
		return Config{}, err
	}
	c := Config{map[string]string{}, map[string][]string{}}
	for _, entry := range configapi.Defaults {
		key, value, _ := strings.Cut(entry, "=")
		if slices.Contains(configapi.ScalarKeys, key) {
			c.Scalars[key] = value
		}
	}
	values := map[string]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if control.MatchString(value) {
			return Config{}, fmt.Errorf("configuration value in '%s' contains an ASCII control character", name)
		}
		values[name] = value
	}
	for _, key := range configapi.ScalarKeys {
		if value, ok := values[prefix+key]; ok {
			c.Scalars[key] = value
			delete(values, prefix+key)
		}
	}
	for _, key := range configapi.ArrayKeys {
		items, err := takeArray(values, key)
		if err != nil {
			return Config{}, err
		}
		c.Arrays[key] = items
	}
	for name := range values {
		return Config{}, fmt.Errorf("unknown configuration variable '%s'", name)
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func takeArray(values map[string]string, key string) ([]string, error) {
	bare := prefix + key
	count := 0
	for name := range values {
		suffix, ok := strings.CutPrefix(name, bare+"_")
		if !ok {
			continue
		}
		if !indexPattern.MatchString(suffix) {
			return nil, fmt.Errorf("malformed configuration array member name '%s' (indices are 0 or nonzero decimal without leading zeros)", name)
		}
		count++
	}
	if value, ok := values[bare]; ok {
		if count != 0 {
			return nil, fmt.Errorf("configuration array '%s' mixes the bare variable '%s' with indexed members", key, bare)
		}
		if value != "" {
			return nil, fmt.Errorf("non-empty bare configuration array variable '%s' (use indexed %s_0.. members; leave it empty for an explicitly empty array)", bare, bare)
		}
		delete(values, bare)
	}
	// Bound allocation by the number of actual names, never by a supplied index.
	items := make([]string, count)
	for i := range items {
		name := bare + "_" + strconv.Itoa(i)
		value, ok := values[name]
		if !ok {
			for member := range values {
				if strings.HasPrefix(member, bare+"_") {
					return nil, fmt.Errorf("configuration array '%s' has a gap: found member '%s' but '%s' is missing", key, member, name)
				}
			}
		}
		if value == "" {
			return nil, fmt.Errorf("empty configuration array member '%s'", name)
		}
		items[i] = value
		delete(values, name)
	}
	return items, nil
}

var scripts = []string{"HOME_SETUP_SCRIPT", "SETUP_INPUT_SCRIPT"}

func (c Config) validate() error {
	for _, key := range []string{"EPHEMERAL_HOME", "GIT_RELAY_PROJECT_CONFIG"} {
		if v := c.Scalars[key]; v != "true" && v != "false" {
			return fmt.Errorf("invalid %s (expected exactly true or false)", key)
		}
	}
	if c.Scalars["SETUP_INPUT_SCRIPT"] != "" && c.Scalars["HOME_SETUP_SCRIPT"] == "" {
		return errors.New("SETUP_INPUT_SCRIPT requires HOME_SETUP_SCRIPT")
	}
	for _, key := range scripts {
		if path := c.Scalars[key]; path != "" && !pathpolicy.ValidMountPath(path) {
			return fmt.Errorf("invalid %s path '%s'", key, path)
		}
	}
	switch c.Scalars["GIT_RELAY"] {
	case "direct", "hold", "off":
	default:
		return errors.New("invalid GIT_RELAY (expected exactly direct, hold or off)")
	}
	if _, err := hostinputs.ParseAllow(c.Arrays["GIT_RELAY_ALLOW"]); err != nil {
		return err
	}
	for _, host := range c.Arrays["EGRESS_ALLOW"] {
		name := strings.TrimPrefix(host, "*.")
		// A DNS name fits on one tinyproxy filter line even with every dot escaped.
		if len(name) > 253 || !hostname.MatchString(name) || addressLike.MatchString(name) {
			return fmt.Errorf("invalid EGRESS_ALLOW host '%s' (use github.com or *.github.com, hostname up to 253 characters, no numeric addresses)", host)
		}
	}
	for _, key := range configapi.ArrayKeys {
		if arrayKinds[key] == "set" {
			continue
		}
		for i, path := range c.Arrays[key] {
			if !pathpolicy.ValidMountPath(path) {
				return fmt.Errorf("invalid %s path '%s' (use a non-empty project-relative path without dot segments, colons, or a trailing slash)", key, path)
			}
			if arrayKinds[key] == "hidden" {
				for _, prev := range c.Arrays[key][:i] {
					if path != prev && overlap(path, prev) {
						return fmt.Errorf("overlapping %s paths: %s and %s", key, prev, path)
					}
				}
			}
		}
	}
	return nil
}

func overlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

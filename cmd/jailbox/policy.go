package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/internal/hostinputs"
)

type policy map[string][]string

func (p policy) get(key string) string {
	if value, ok := p[key]; ok {
		return strings.Join(value, ",")
	}
	for _, entry := range defaults {
		k, v, _ := strings.Cut(entry, "=")
		if k == key {
			return v
		}
	}
	panic("missing configuration default: " + key)
}

var keyPattern = regexp.MustCompile("^[A-Z][A-Z0-9_]*$")
var control = regexp.MustCompile("[\\x00-\\x1f\\x7f]")

const spaces = " \t\r\n\v\f"

func unquote(value string) (string, error) {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[0] == value[len(value)-1] {
		return value[1 : len(value)-1], nil
	}
	if strings.ContainsAny(value, "\"'") {
		return "", errors.New("mismatched or embedded quote in value")
	}
	return value, nil
}

func parseValue(key, raw string, array bool) ([]string, error) {
	v, err := unquote(strings.Trim(raw, spaces))
	if err != nil || v == "" {
		return nil, err
	}
	items := strings.Split(v, ",")
	if !array && len(items) > 1 {
		return nil, fmt.Errorf("scalar setting '%s' cannot contain a comma", key)
	}
	for i, item := range items {
		if array {
			item, err = unquote(strings.Trim(item, spaces))
			if err != nil {
				return nil, err
			}
			if item == "" {
				return nil, fmt.Errorf("empty list item for '%s'", key)
			}
		}
		switch {
		case control.MatchString(item):
			return nil, errors.New("ASCII control character in value")
		case strings.Contains(item, " "):
			return nil, errors.New("values cannot contain whitespace")
		case strings.ContainsAny(item, "\"`$;&|<>(){}[]"):
			return nil, errors.New("unsupported character in value")
		}
		items[i] = item
	}
	return items, nil
}

func parsePolicy(path, content string) (policy, error) {
	p := policy{}
	first := map[string]int{}
	for i, line := range strings.Split(content, "\n") {
		invalid := func(reason string) error { return fmt.Errorf("invalid config '%s' line %d: %s", path, i+1, reason) }
		if strings.ContainsRune(line, 0) {
			return nil, invalid("NUL byte in file")
		}
		line = strings.Trim(line, spaces)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		array := slices.Contains(arrayKeys, key)
		switch {
		case !ok:
			return nil, invalid("expected KEY=value")
		case !keyPattern.MatchString(key):
			return nil, invalid("invalid key '" + key + "' (use KEY=value with no spaces around =)")
		case !array && !slices.Contains(scalarKeys, key) && !slices.Contains(frontendKeys, key):
			return nil, invalid("unknown setting '" + key + "'")
		case first[key] != 0:
			return nil, invalid(fmt.Sprintf("duplicate setting '%s' (first set on line %d)", key, first[key]))
		}
		first[key] = i + 1
		value, err := parseValue(key, raw, array)
		if err != nil {
			return nil, invalid(err.Error())
		}
		p[key] = value
	}
	switch p.get("EDITOR") {
	case "", "code", "codium":
	default:
		return nil, fmt.Errorf("invalid EDITOR in '%s'; file selection must be codium or code; resolved editor: none", path)
	}
	return p, nil
}

// Inspect components before cleaning the path, including links followed by ..
func configFile(project, path string) (*os.File, error) {
	if control.MatchString(path) {
		return nil, errors.New("path contains an ASCII control character")
	}
	if !filepath.IsAbs(path) {
		path = project + "/" + path
	}
	current := "/"
	for _, part := range strings.Split(path, "/") {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("config path contains a symlink: %s", path)
		}
	}
	f, err := openRegular(path)
	if err != nil {
		return nil, fmt.Errorf("config path is not a readable regular file: %s: %w", path, err)
	}
	return f, nil
}

func loadPolicy(project, selected string) (policy, error) {
	f, err := configFile(project, "jailbox.conf")
	if os.IsNotExist(err) {
		return nil, errors.New("Project is not initialized: jailbox.conf is required even with --config. Run 'jailbox init'.")
	}
	if err != nil {
		return nil, err
	}
	if selected != "" {
		f.Close()
		f, err = configFile(project, selected)
		if err != nil {
			return nil, err
		}
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	path := filepath.Clean(f.Name())
	p, err := parsePolicy(path, string(data))
	if err != nil {
		return nil, err
	}
	anchors := p["PROTECTION_ANCHORS"]
	anchors = appendUnique(anchors, "jailbox.conf")
	if rel, err := filepath.Rel(project, path); err == nil && filepath.IsLocal(rel) {
		anchors = appendUnique(anchors, rel)
	}
	p["PROTECTION_ANCHORS"] = anchors
	return p, nil
}

func appendUnique(items []string, values ...string) []string {
	for _, v := range values {
		if !slices.Contains(items, v) {
			items = append(items, v)
		}
	}
	return items
}

func cleanEnvironment(inherited []string, notice io.Writer) []string {
	env := make([]string, 0, len(inherited))
	var ignored []string
	for _, s := range inherited {
		key, _, _ := strings.Cut(s, "=")
		if strings.HasPrefix(key, "JAILBOX_CONFIG_") {
			ignored = append(ignored, fmt.Sprintf("%q", key))
			continue
		}
		if key != hostinputs.LaunchCheckEnv {
			env = append(env, s)
		}
	}
	if len(ignored) > 0 && notice != nil {
		fmt.Fprintf(notice, "Notice: ignoring inherited machine configuration: %s. Machine callers use jailcore up with the matching machine environment.\n", strings.Join(ignored, " "))
	}
	return env
}

func (p policy) environment(inherited []string, mode string, notice io.Writer) ([]string, []string) {
	env := cleanEnvironment(inherited, notice)
	for _, k := range scalarKeys {
		if _, ok := p[k]; ok {
			env = append(env, "JAILBOX_CONFIG_"+k+"="+p.get(k))
		}
	}
	var hosts []string
	for _, k := range arrayKeys {
		items := p[k]
		if k == "EGRESS_ALLOW" && len(items) > 0 {
			hosts = appendUnique(nil, items...)
			hosts = appendUnique(hosts, editors[mode].domains...)
			items = hosts
		}
		if _, ok := p[k]; ok && len(items) == 0 {
			env = append(env, "JAILBOX_CONFIG_"+k+"=")
		}
		for i, v := range items {
			env = append(env, fmt.Sprintf("JAILBOX_CONFIG_%s_%d=%s", k, i, v))
		}
	}
	return env, hosts
}

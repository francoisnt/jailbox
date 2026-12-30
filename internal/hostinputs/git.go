// Package hostinputs identifies the exact host inputs used by a launch.
package hostinputs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

func Digest(parts ...string) string {
	h := sha256.New()
	for _, s := range parts {
		fmt.Fprintf(h, "%d:", len(s))
		h.Write([]byte(s))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

type Remote struct {
	Name           string
	URLs, PushURLs []string
	Destination    string
	Settings       string
}

func SettingsDigest(settings [][2]string) string {
	var parts []string
	for _, s := range settings {
		parts = append(parts, s[0], s[1])
	}
	return Digest(parts...)
}

func (r Remote) Scope() string {
	return Digest(r.Name, strings.Join(r.URLs, "\x00"), strings.Join(r.PushURLs, "\x00"), r.Destination, r.Settings)
}

var errGit = errors.New("could not determine Git launch permissions from host configuration")

// Read only configuration. Never inherit a repository selection or tracing,
// and never forward Git output containing addresses or authentication data.
func gitOutput(ctx context.Context, git, dir string, env []string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, git, args...)
	cmd.Dir = dir
	cmd.Env = env
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	data, err := cmd.Output()
	if err != nil || diagnostics.Len() != 0 {
		return "", errGit
	}
	return string(data), nil
}

func InspectGit(ctx context.Context, git, project string, programs, direct bool) ([]Remote, error) {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") || strings.HasPrefix(entry, "GIT_CONFIG_") {
			env = append(env, entry)
		}
	}
	env = append(env, "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0")
	data, err := gitOutput(ctx, git, project, env, "config", "--includes", "--list", "--null")
	if err != nil {
		return nil, err
	}
	remotes := map[string]*Remote{}
	var settings [][2]string
	rewrites := false
	for record := range strings.SplitSeq(data, "\x00") {
		if record == "" {
			continue
		}
		key, value, ok := strings.Cut(record, "\n")
		if !ok {
			value = "true"
		}
		if strings.HasPrefix(key, "url.") {
			rewrites = true
		}
		if programs {
			settings = append(settings, [2]string{key, value})
		}
		rest, ok := strings.CutPrefix(key, "remote.")
		i := strings.LastIndexByte(rest, '.')
		if !ok || i <= 0 {
			continue
		}
		name := rest[:i]
		if strings.HasPrefix(name, "-") {
			continue
		}
		if remotes[name] == nil {
			remotes[name] = &Remote{Name: name}
		}
		r := remotes[name]
		switch rest[i+1:] {
		case "url":
			r.URLs = append(r.URLs, value)
		case "pushurl":
			r.PushURLs = append(r.PushURLs, value)
		}
	}
	var result []Remote
	for _, r := range remotes {
		if len(r.URLs) == 0 || slices.ContainsFunc(r.URLs, func(s string) bool { return strings.HasPrefix(s, "jailbox::") }) {
			continue
		}
		if programs {
			var selected [][2]string
			for _, s := range settings {
				if ConnectionSetting(s[0], r.Name) {
					selected = append(selected, s)
				}
			}
			r.Settings = SettingsDigest(selected)
		}
		result = append(result, *r)
	}
	slices.SortFunc(result, func(a, b Remote) int { return strings.Compare(a.Name, b.Name) })
	if !direct || len(result) == 0 {
		return result, nil
	}
	// A single explicit address without rewrites needs no extra Git
	// processes. The transfer also checks Git's actual resolved address.
	if !rewrites {
		for i, r := range result {
			urls := r.PushURLs
			if len(urls) == 0 {
				urls = r.URLs
			}
			if len(urls) != 1 || urls[0] == "" || strings.ContainsAny(urls[0], "\n\r") {
				return nil, errGit
			}
			result[i].Destination = urls[0]
		}
		return result, nil
	}
	// Without repository programs, resolve rewrites in an empty repository
	// just like a relay mirror. Never consult local URL rewrites in this mode.
	dir := project
	if !programs {
		temp, err := TemporaryRoot(project)
		if err != nil {
			return nil, err
		}
		dir, err = os.MkdirTemp(temp, "jailbox-destinations-")
		if err != nil {
			return nil, errGit
		}
		defer os.RemoveAll(dir)
		if _, err = gitOutput(ctx, git, dir, env, "init", "-q", "--bare", "--template=", "--initial-branch=main"); err != nil {
			return nil, err
		}
		env = append(env, "GIT_DIR="+filepath.Clean(dir))
	}
	for i, r := range result {
		var args []string
		commandEnv := env
		if !programs {
			// get-url requires a locally declared remote. Only the name goes
			// on disk. Supply each address through the environment.
			if _, err := gitOutput(ctx, git, dir, env, "config", "--local", "remote."+r.Name+".skipDefaultUpdate", "true"); err != nil {
				return nil, err
			}
			add := func(key, v string) {
				variable := fmt.Sprintf("JAILBOX_ADDRESS_%d", len(args))
				args = append(args, "--config-env=remote."+r.Name+"."+key+"="+variable)
				commandEnv = append(commandEnv, variable+"="+v)
			}
			for _, v := range r.URLs {
				add("url", v)
			}
			for _, v := range r.PushURLs {
				add("pushurl", v)
			}
		}
		address, err := gitOutput(ctx, git, dir, commandEnv, append(args, "remote", "get-url", "--all", "--push", r.Name)...)
		address = strings.TrimSuffix(address, "\n")
		if err != nil || address == "" || strings.ContainsAny(address, "\n\r") {
			return nil, errGit
		}
		result[i].Destination = address
	}
	return result, nil
}

// ConnectionSetting selects the replayed scope. Git lists section and
// variable names in lowercase and keeps subsection case.
func ConnectionSetting(key, remote string) bool {
	section, rest, ok := strings.Cut(key, ".")
	if !ok {
		return false
	}
	subsection, variable := "", rest
	if index := strings.LastIndexByte(rest, '.'); index >= 0 {
		subsection, variable = rest[:index], rest[index+1:]
	}
	switch section {
	case "http", "credential", "url", "ssh", "protocol":
		return true
	case "core":
		return subsection == "" && slices.Contains([]string{"sshcommand", "askpass", "gitproxy"}, variable)
	case "remote":
		// The mirror's own configuration lists the remote addresses as
		// written, so Git treats the remote as configured.
		return subsection == remote && slices.Contains([]string{"proxy", "proxyauthmethod",
			"vcs", "uploadpack", "receivepack", "serveroption"}, variable)
	}
	return false
}

func GitDigest(remotes []Remote) string {
	var parts []string
	for _, r := range remotes {
		parts = append(parts, r.Scope())
	}
	return Digest(parts...)
}

func TemporaryRoot(project string) (string, error) {
	for _, candidate := range []string{os.TempDir(), "/tmp"} {
		temp, err := filepath.EvalSymlinks(candidate)
		if err != nil || !filepath.IsAbs(temp) {
			continue
		}
		inside, err := ContainsPath(project, temp, false)
		if err == nil && !inside {
			return temp, nil
		}
	}
	return "", errors.New("Git inspection needs a temporary directory outside the host checkout")
}

func WithinProject(project, path string) bool {
	if relative, err := filepath.Rel(project, path); err == nil && filepath.IsLocal(relative) {
		return true
	}
	inside, err := ContainsPath(project, path, true)
	return err != nil || inside
}

// ContainsPath compares existing ancestors by identity. Callers resolve links
// before walking parents so a link into a subdirectory cannot hide its root.
func ContainsPath(project, path string, allowMissing bool) (bool, error) {
	root, err := os.Stat(project)
	if err != nil {
		return false, err
	}
	if !root.IsDir() {
		return false, errors.New("project is not a directory")
	}
	for {
		candidate, err := os.Stat(path)
		if err != nil {
			if !allowMissing || !errors.Is(err, os.ErrNotExist) {
				return false, err
			}
		} else {
			if os.SameFile(root, candidate) {
				return true, nil
			}
			allowMissing = false
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false, nil
		}
		path = parent
	}
}

// PushAllow records the three fixed exceptions to the default push refusals.
// It does not authorize publication or exempt any commit from path checks.
type PushAllow struct {
	Delete       bool
	ForceDefault bool
	Tags         bool
}

// ParseAllow validates GIT_RELAY_ALLOW members.
func ParseAllow(members []string) (PushAllow, error) {
	var allow PushAllow
	for _, member := range members {
		switch member {
		case "delete":
			allow.Delete = true
		case "force-default":
			allow.ForceDefault = true
		case "tags":
			allow.Tags = true
		default:
			return allow, errors.New("invalid GIT_RELAY_ALLOW member (expected delete, force-default or tags)")
		}
	}
	return allow, nil
}

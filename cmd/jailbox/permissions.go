package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/hostinputs"
)

type permission struct {
	name, digest, description string
	once                      bool
}

const warning = "GIT_RELAY_PROJECT_CONFIG=true lets Git run programs on your host with your permissions during fetches and pushes, including fetches triggered by jailbox review. The host repository's Git connection and authentication settings in .git/config and included Git configuration files can select those programs. A fetch address can also select a helper, including after URL rewriting. Reusing an active launch checks for address changes. After jailbox stop, a fresh launch can reuse this permission to run programs even if the fetch address selects a different helper. Direct pushes need separate approval. Do not enable this if another sandbox can change those settings, including through a linked worktree."

const directWarning = "Set up branch protection on the server first because direct allows history rewrites on any branch using your own rights, including any right to bypass protection."

func stateHome() string {
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		root = filepath.Join(os.Getenv("HOME"), hostinputs.DefaultStateDir)
	}
	return root
}

func stateDirectory(project, name string, create bool) (string, error) {
	root := stateHome()
	if !filepath.IsAbs(root) || control.MatchString(root) {
		return "", errors.New("permissions require an absolute host state path")
	}
	dir := filepath.Join(root, "jailbox", name)
	// Resolve the existing ancestor before creating anything. Reject aliases
	// into the checkout even when part of the state path does not exist.
	for parent := dir; ; parent = filepath.Dir(parent) {
		info, err := os.Lstat(parent)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.IsDir() || withinProject(project, parent) {
			return "", errors.New("unsafe host permissions path")
		}
		resolved, err := filepath.EvalSymlinks(parent)
		if err != nil || withinProject(project, resolved) {
			return "", errors.New("unsafe host permissions path")
		}
		break
	}
	if !create {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			return dir, nil
		}
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if !privatePath(dir, os.ModeDir|0700) {
		return "", errors.New("unsafe host permissions directory")
	}
	return dir, nil
}

func authorize(ctx context.Context, project, id string, requests []permission, input io.Reader, output io.Writer) error {
	if len(requests) == 0 {
		return nil
	}
	dir, err := stateDirectory(project, "permissions", true)
	if err != nil {
		return err
	}
	reader := bufio.NewReader(input)
	for _, request := range requests {
		path := filepath.Join(dir, id+"-"+request.name)
		value := hostinputs.Digest(project, request.name, request.digest) + "\n"
		if !request.once {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				if !privatePath(path, 0600) {
					return errors.New("unsafe host permission record")
				}
				stored, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				if string(stored) == value {
					continue
				}
			}
		}
		if _, err := fmt.Fprintln(output, request.description); err != nil {
			return err
		}
		if request.once {
			fmt.Fprintln(output, "This destination may contain credentials. Approval cannot be saved and is required on every launch or reuse.")
		}
		if _, err := fmt.Fprint(output, "Allow this host access? [y/N] "); err != nil {
			return err
		}
		line, err := readAnswer(ctx, reader)
		answer := strings.ToLower(line)
		if err != nil || answer != "y" && answer != "yes" {
			return errors.New("host permission denied")
		}
		if !request.once {
			if err := saveGrant(dir, path, value); err != nil {
				return err
			}
		}
	}
	return nil
}

func saveGrant(dir, path, value string) error {
	f, err := os.CreateTemp(dir, ".grant-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(value)
	if err = errors.Join(err, f.Chmod(0600), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func projectID(project string) string { return hostinputs.ProjectID(project) }

func (p policy) permissions(ctx context.Context, project string) (hostinputs.LaunchDigest, error) {
	provider, recipient := p.get("SETUP_INPUT_SCRIPT"), p.get("HOME_SETUP_SCRIPT")
	mode, programs, allow := p.get("GIT_RELAY"), p.get("GIT_RELAY_PROJECT_CONFIG"), p.get("GIT_RELAY_ALLOW")
	workspace, err := hostinputs.Workspace(project, mode)
	if err != nil {
		return "", err
	}
	if mode != "direct" && mode != "hold" && mode != "off" {
		return "", errors.New("invalid GIT_RELAY (expected direct, hold or off)")
	}
	if programs != "true" && programs != "false" {
		return "", errors.New("invalid GIT_RELAY_PROJECT_CONFIG (expected true or false)")
	}
	if provider != "" && recipient == "" {
		return "", errors.New("SETUP_INPUT_SCRIPT requires HOME_SETUP_SCRIPT")
	}
	if allow != "" {
		if _, err := hostinputs.ParseAllow(strings.Split(allow, ",")); err != nil {
			return "", err
		}
	}
	id := projectID(project)
	var requests []permission
	var pair, relay string
	if provider != "" {
		var err error
		pair, err = setupPair(project, provider, recipient)
		if err != nil {
			return "", err
		}
		requests = append(requests, permission{"setup", pair, fmt.Sprintf("Run SETUP_INPUT_SCRIPT %q on your host as you and send its output to HOME_SETUP_SCRIPT %q in the sandbox.", provider, recipient), false})
	}
	if workspace == "checkout" {
		requests = append(requests, permission{"mount", "checkout", "Mount the original Git checkout directly? Edits affect host files immediately. Git metadata may be writable. Project settings can change which paths are writable.", false})
	}
	if workspace == "clone" && (mode == "direct" || programs == "true") {
		git, err := exec.LookPath("git")
		if err != nil {
			return "", err
		}
		git, err = filepath.EvalSymlinks(git)
		if err != nil || !filepath.IsAbs(git) || withinProject(project, git) {
			return "", errors.New("host Git must be outside the checkout")
		}
		remotes, err := hostinputs.InspectGit(ctx, git, project, programs == "true", mode == "direct")
		if err != nil {
			return "", err
		}
		relay = hostinputs.GitDigest(remotes)
		// The launch checksum covers all raw addresses. Saved push
		// permission covers the resolved destinations and Git settings.
		var descriptions, settings, destinations []string
		once := false
		for _, r := range remotes {
			settings = append(settings, r.Name, r.Settings)
			if mode != "direct" {
				continue
			}
			destinations = append(destinations, r.Destination)
			display, safe := hostinputs.Destination(r.Destination)
			descriptions = append(descriptions, fmt.Sprintf("%q → %s", r.Name, display))
			once = once || !safe
		}
		settingsDigest := hostinputs.Digest(settings...)
		if programs == "true" {
			requests = append(requests, permission{"programs", settingsDigest, warning, false})
		}
		if mode == "direct" {
			if len(descriptions) == 0 {
				descriptions = append(descriptions, "no host remotes")
			}
			extra := strings.Split(allow, ",")
			slices.Sort(extra)
			grant := hostinputs.Digest(settingsDigest, hostinputs.Digest(destinations...), strings.Join(slices.Compact(extra), ","))
			displayAllow := allow
			if displayAllow == "" {
				displayAllow = "none"
			}
			requests = append(requests, permission{"direct", grant, fmt.Sprintf("Allow direct Git pushes from the sandbox as you to %s. Extra push permissions (GIT_RELAY_ALLOW) %s.", strings.Join(descriptions, ", "), strconv.Quote(displayAllow)) + " " + directWarning, once})
		}
	}
	if err := authorize(ctx, project, id, requests, os.Stdin, os.Stderr); err != nil {
		return "", err
	}
	return hostinputs.LaunchInputs{
		Project: project, Workspace: workspace, SetupDigest: pair, RelayScope: relay,
		RelayMode: mode, ProjectConfig: programs, Allow: allow,
	}.Digest(), nil
}

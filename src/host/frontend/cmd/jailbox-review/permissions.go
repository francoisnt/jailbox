package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/forwardpolicy"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

type permission struct {
	name, digest, description string
	once                      bool
}

const warning = "GIT_RELAY_PROJECT_CONFIG=true lets Git run programs on your host with your permissions during fetches and pushes, including fetches triggered by jailbox review. The host repository's Git connection and authentication settings in .git/config and included Git configuration files can select those programs. Do not enable this if another sandbox can change those settings, including through a linked worktree."

func grantDirectory(project string) (string, error) {
	root := os.Getenv("XDG_STATE_HOME")
	if root == "" {
		root = filepath.Join(os.Getenv("HOME"), ".local", "state")
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("permissions require an absolute host state path")
	}
	dir := filepath.Join(root, "jailbox", "permissions")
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
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	if !privatePath(dir, os.ModeDir|0700) {
		return "", errors.New("unsafe host permissions directory")
	}
	return dir, nil
}

func privatePath(path string, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode() == mode && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid())
}

func authorize(ctx context.Context, project, id string, requests []permission, input io.Reader, output io.Writer) error {
	if len(requests) == 0 {
		return nil
	}
	dir, err := grantDirectory(project)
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

func permissions(ctx context.Context, args []string) error {
	var project, provider, recipient, policy, mode, programs, allow string
	flags := flag.NewFlagSet("permissions", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.StringVar(&project, "project", "", "physical checkout path")
	flags.StringVar(&provider, "provider", "", "SETUP_INPUT_SCRIPT")
	flags.StringVar(&recipient, "recipient", "", "HOME_SETUP_SCRIPT")
	flags.StringVar(&policy, "policy", "", "HOST_COMMAND_POLICY")
	flags.StringVar(&mode, "relay", "", "GIT_RELAY")
	flags.StringVar(&programs, "project-config", "", "GIT_RELAY_PROJECT_CONFIG")
	flags.StringVar(&allow, "allow", "", "GIT_RELAY_ALLOW")
	// Every input, including an empty one, must be supplied exactly once.
	var required []string
	flags.VisitAll(func(f *flag.Flag) { required = append(required, "--"+f.Name) })
	if err := flags.Parse(args); err != nil || len(args) != len(required) || flags.NFlag() != len(required) {
		return fmt.Errorf("permissions requires exactly one each of %s (use --name=value)", strings.Join(required, ", "))
	}
	if !filepath.IsAbs(project) || filepath.Clean(project) != project {
		return errors.New("permissions requires an absolute, clean project path")
	}
	if mode != "direct" && mode != "hold" && mode != "off" {
		return errors.New("invalid GIT_RELAY (expected direct, hold or off)")
	}
	if programs != "true" && programs != "false" {
		return errors.New("invalid GIT_RELAY_PROJECT_CONFIG (expected true or false)")
	}
	if provider != "" && recipient == "" {
		return errors.New("SETUP_INPUT_SCRIPT requires HOME_SETUP_SCRIPT")
	}
	if allow != "" {
		if _, err := hostinputs.ParseAllow(strings.Split(allow, ",")); err != nil {
			return err
		}
	}
	id := fmt.Sprintf("%x", sha256.Sum256([]byte(project)))[:12]
	var requests []permission
	var pair, forward, relay string
	if provider != "" {
		var err error
		pair, err = hostinputs.SetupPair(project, provider, recipient, "", "")
		if err != nil {
			return err
		}
		requests = append(requests, permission{"setup", pair, fmt.Sprintf("Run SETUP_INPUT_SCRIPT %q on your host as you and send its output to HOME_SETUP_SCRIPT %q in the sandbox.", provider, recipient), false})
	}
	if policy != "" {
		request, err := commandPermission(project, policy)
		if err != nil {
			return err
		}
		forward = request.digest
		requests = append(requests, request)
	}
	if mode != "off" && (mode == "direct" || programs == "true") {
		_, err := os.Lstat(filepath.Join(project, ".git"))
		if err == nil {
			git, err := exec.LookPath("git")
			if err != nil {
				return err
			}
			git, err = filepath.EvalSymlinks(git)
			if err != nil || !filepath.IsAbs(git) || withinProject(project, git) {
				return errors.New("host Git must be outside the checkout")
			}
			remotes, err := hostinputs.InspectGit(ctx, git, project, programs == "true", mode == "direct")
			if err != nil {
				return err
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
				requests = append(requests, permission{"direct", grant, fmt.Sprintf("Allow direct Git pushes from the sandbox as you to %s. Extra push permissions (GIT_RELAY_ALLOW) %s.", strings.Join(descriptions, ", "), strconv.Quote(displayAllow)), once})
			}
		} else if !os.IsNotExist(err) {
			return errors.New("could not inspect the Git checkout")
		}
	}
	if err := authorize(ctx, project, id, requests, os.Stdin, os.Stderr); err != nil {
		return err
	}
	_, err := fmt.Println(id, hostinputs.Digest(project, pair, forward, relay, mode, programs, allow))
	return err
}

// Never print policy text, including parse errors that can quote user data.
// The digest and the description both come from the same bounded read.
func commandPermission(project, path string) (permission, error) {
	file, err := hostinputs.OpenFile(project, path)
	if err != nil {
		return permission{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, forwardpolicy.Limit+1))
	if err != nil {
		return permission{}, err
	}
	rules, err := forwardpolicy.Compile(string(data), nil)
	if err != nil {
		return permission{}, errors.New("invalid HOST_COMMAND_POLICY. Check the policy syntax and 32 KiB limit")
	}
	var description strings.Builder
	fmt.Fprintf(&description, "Let the sandbox run these commands on your host as you under HOST_COMMAND_POLICY %q?\n", path)
	const maxLines = 20
	lines := 0
	for _, name := range slices.Sorted(maps.Keys(rules)) {
		for _, section := range rules[name] {
			for _, rule := range section.Rules {
				lines++
				if lines > maxLines {
					continue
				}
				patterns := 0
				for _, arg := range rule.Arguments {
					if arg.Pattern != "" {
						patterns++
					}
				}
				fmt.Fprintf(&description, "  Line %d — allow %s", rule.Line, name)
				count := len(section.Words) + len(rule.Arguments)
				if count == 0 {
					description.WriteString(" without arguments")
				} else {
					fmt.Fprintf(&description, " with %d argument", count)
					if count != 1 {
						description.WriteString("s")
					}
					fmt.Fprintf(&description, " (%d literal, %d pattern)", count-patterns, patterns)
				}
				description.WriteByte('\n')
			}
		}
	}
	if lines == 0 {
		description.WriteString("  No commands are allowed.\n")
	}
	if lines > maxLines {
		fmt.Fprintf(&description, "  %d additional allow rules omitted.\n", lines-maxLines)
	}
	description.WriteString("Argument values, patterns, insertions, logging and fallback settings are hidden. Check the file before approving.")
	digest := hostinputs.Digest(path, fmt.Sprintf("%x", sha256.Sum256(data)))
	return permission{"commands", digest, description.String(), false}, nil
}

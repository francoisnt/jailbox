package relayconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/container/internal/imagegit"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

const permissionsHook = "hook.jailbox-path-permissions"

type configuredHook struct {
	section string
	command string
	events  []string
}

var configuredHooks = []configuredHook{
	{permissionsHook, "reconcile-permissions", []string{"post-checkout", "post-merge", "post-rewrite", "post-commit"}},
	{"hook.jailbox-commit-check", "check-commit", []string{"pre-commit"}},
}

var gitVersion = regexp.MustCompile(`^git version ([0-9]+)\.([0-9]+)(?:\.|\s|$)`)

func supportsConfiguredHooks(version []byte) bool {
	fields := gitVersion.FindSubmatch(version)
	if fields == nil {
		return false
	}
	major, majorErr := strconv.Atoi(string(fields[1]))
	minor, minorErr := strconv.Atoi(string(fields[2]))
	return majorErr == nil && minorErr == nil && (major > 2 || major == 2 && minor >= 54)
}

func (hook configuredHook) commandLine() string {
	return forwardproto.ContainerHelper + " " + buildversion.Version + " " + hook.command
}

func (hook configuredHook) hasForeignCommand(commands []byte) bool {
	if len(commands) == 0 {
		return false
	}
	managed := regexp.MustCompile(`^` + regexp.QuoteMeta(forwardproto.ContainerHelper) +
		` (?:dev|[0-9]+\.[0-9]+\.[0-9]+) ` + regexp.QuoteMeta(hook.command) + `$`)
	for command := range bytes.SplitSeq(bytes.TrimSuffix(commands, []byte{0}), []byte{0}) {
		if !managed.Match(command) {
			return true
		}
	}
	return false
}

func effectiveHookCommands(git, project, key string, remotes []string) ([]byte, error) {
	cmd := imagegit.Command(git, "config", "--includes", "--null", "--get-all", key)
	cmd.Dir = project
	// Consider includes that become active when the pending relay URLs are
	// published, as well as includes already active in the live config.
	cmd.Env = append(cmd.Env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(remotes)))
	for i, name := range remotes {
		cmd.Env = append(cmd.Env, fmt.Sprintf("GIT_CONFIG_KEY_%d=remote.%s.url", i, name),
			fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, relayURL(name)))
	}
	commands, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(exit.Stderr) == 0 && len(commands) == 0 {
		return nil, nil
	}
	return commands, err
}

func syncHooks(git, project string, remotes, localKeys []string, run func(...string) ([]byte, error), edit func(...string) error, diagnostics io.Writer) error {
	version, err := imagegit.Command(git, "--version").Output()
	if err != nil {
		return fmt.Errorf("could not check sandbox Git version: %w", err)
	}

	supported := supportsConfiguredHooks(version)
	for _, hook := range configuredHooks {
		if err := hook.sync(git, project, remotes, localKeys, run, edit, diagnostics, supported); err != nil {
			return err
		}
	}
	return nil
}

// An existing project command takes precedence, so a collision can only
// cost advisory feedback.
func (hook configuredHook) sync(git, project string, remotes, localKeys []string, run func(...string) ([]byte, error), edit func(...string) error, diagnostics io.Writer, supported bool) error {
	key := hook.section + ".command"
	foreign := false
	if slices.ContainsFunc(localKeys, func(local string) bool {
		end := strings.LastIndexByte(local, '.')
		return end >= 0 && local[:end] == hook.section
	}) {
		var command []byte
		if slices.Contains(localKeys, key) {
			var err error
			command, err = run("--null", "--get-all", key)
			if err != nil {
				return fmt.Errorf("could not read the sandbox Git hook command: %w", err)
			}
		}
		foreign = len(command) == 0 || hook.hasForeignCommand(command)
		if !foreign {
			if err := edit("--remove-section", hook.section); err != nil {
				return err
			}
		}
	}
	if !supported {
		return nil
	}
	if !foreign {
		commands, err := effectiveHookCommands(git, project, key, remotes)
		if err != nil {
			return fmt.Errorf("could not read effective sandbox Git hook configuration: %w", err)
		}
		foreign = hook.hasForeignCommand(commands)
	}
	if foreign {
		fmt.Fprintf(diagnostics, "Warning: jailbox advisory Git hooks were skipped for %s because Git configuration already uses that name.\n", hook.section)
		return nil
	}
	if err := edit("--add", key, hook.commandLine()); err != nil {
		return err
	}
	for _, event := range hook.events {
		if err := edit("--add", hook.section+".event", event); err != nil {
			return err
		}
	}
	return nil
}

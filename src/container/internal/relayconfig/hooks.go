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
const permissionsCommandKey = permissionsHook + ".command"

var gitVersion = regexp.MustCompile(`^git version ([0-9]+)\.([0-9]+)(?:\.|\s|$)`)
var managedPermissionsCommand = regexp.MustCompile(`^` + regexp.QuoteMeta(forwardproto.ContainerHelper) +
	` (?:dev|[0-9]+\.[0-9]+\.[0-9]+) reconcile-permissions$`)

func supportsConfiguredHooks(version []byte) bool {
	fields := gitVersion.FindSubmatch(version)
	if fields == nil {
		return false
	}
	major, majorErr := strconv.Atoi(string(fields[1]))
	minor, minorErr := strconv.Atoi(string(fields[2]))
	return majorErr == nil && minorErr == nil && (major > 2 || major == 2 && minor >= 54)
}

func permissionsCommand() string {
	return forwardproto.ContainerHelper + " " + buildversion.Version + " reconcile-permissions"
}

func hasForeignCommand(commands []byte) bool {
	if len(commands) == 0 {
		return false
	}
	for command := range bytes.SplitSeq(bytes.TrimSuffix(commands, []byte{0}), []byte{0}) {
		if !managedPermissionsCommand.Match(command) {
			return true
		}
	}
	return false
}

func effectivePermissionsCommands(git, project string, remotes []string) ([]byte, error) {
	cmd := imagegit.Command(git, "config", "--includes", "--null", "--get-all", permissionsCommandKey)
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

// Manage one reserved local hook section. An existing project command takes
// precedence, so a collision can only cost advisory feedback.
func syncPermissionsHook(git, project string, remotes, localKeys []string, run func(...string) ([]byte, error), edit func(...string) error, diagnostics io.Writer) error {
	version, err := imagegit.Command(git, "--version").Output()
	if err != nil {
		return fmt.Errorf("could not check sandbox Git version: %w", err)
	}

	supported := supportsConfiguredHooks(version)
	foreign := false
	if slices.ContainsFunc(localKeys, func(key string) bool {
		end := strings.LastIndexByte(key, '.')
		return end >= 0 && key[:end] == permissionsHook
	}) {
		var command []byte
		if slices.Contains(localKeys, permissionsCommandKey) {
			command, err = run("--null", "--get-all", permissionsCommandKey)
			if err != nil {
				return fmt.Errorf("could not read the sandbox Git hook command: %w", err)
			}
		}
		foreign = len(command) == 0 || hasForeignCommand(command)
		if !foreign {
			if err := edit("--remove-section", permissionsHook); err != nil {
				return err
			}
		}
	}
	if !supported {
		return nil
	}
	if !foreign {
		commands, err := effectivePermissionsCommands(git, project, remotes)
		if err != nil {
			return fmt.Errorf("could not read effective sandbox Git hook configuration: %w", err)
		}
		foreign = hasForeignCommand(commands)
	}
	if foreign {
		fmt.Fprintf(diagnostics, "Warning: jailbox advisory Git hooks were skipped because Git configuration already uses %s.\n", permissionsHook)
		return nil
	}
	if err := edit("--add", permissionsCommandKey, permissionsCommand()); err != nil {
		return err
	}
	for _, event := range []string{"post-checkout", "post-merge", "post-rewrite", "post-commit"} {
		if err := edit("--add", permissionsHook+".event", event); err != nil {
			return err
		}
	}
	return nil
}

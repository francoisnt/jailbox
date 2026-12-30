package relayconfig

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/imagegit"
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

func (hook configuredHook) hasForeignCommand(commands []string) bool {
	if len(commands) == 0 {
		return false
	}
	managed := regexp.MustCompile(`^` + regexp.QuoteMeta(forwardproto.ContainerHelper) +
		` (?:dev|[0-9]+\.[0-9]+\.[0-9]+) ` + regexp.QuoteMeta(hook.command) + `$`)
	for _, command := range commands {
		if !managed.MatchString(command) {
			return true
		}
	}
	return false
}

// UpdateHooks runs only after observing the developer's effective settings.
func UpdateHooks(conflicts map[string]bool, diagnostics io.Writer) error {
	git, err := imagegit.Path()
	if err != nil {
		return err
	}
	return syncHooks(git, forwardproto.Project, conflicts, diagnostics)
}

func syncHooks(git, project string, conflicts map[string]bool, diagnostics io.Writer) error {
	version, err := imagegit.Command(git, "--version").Output()
	if err != nil {
		return fmt.Errorf("could not check sandbox Git version: %w", err)
	}

	supported := supportsConfiguredHooks(version)
	return updateConfig(git, project, func(file configFile) error {
		return file.syncHooks(supported, conflicts, diagnostics)
	})
}

func (file configFile) syncHooks(install bool, conflicts map[string]bool, diagnostics io.Writer) error {
	for _, hook := range configuredHooks {
		if err := hook.sync(file, diagnostics, install, conflicts[hook.section]); err != nil {
			return err
		}
	}
	return nil
}

// An existing project command takes precedence, so a collision can only
// cost advisory feedback.
func (hook configuredHook) sync(file configFile, diagnostics io.Writer, supported, conflict bool) error {
	edit := file.edit
	key := hook.section + ".command"
	var commands, events []string
	present := false
	for _, entry := range file.entries {
		local, value, _ := strings.Cut(entry, "\n")
		end := strings.LastIndexByte(local, '.')
		if end < 0 || local[:end] != hook.section {
			continue
		}
		present = true
		switch local {
		case key:
			commands = append(commands, value)
		case hook.section + ".event":
			events = append(events, value)
		}
	}
	foreign := false
	if present {
		if supported && !conflict && slices.Equal(commands, []string{hook.commandLine()}) && slices.Equal(events, hook.events) {
			return nil
		}
		foreign = len(commands) == 0 || hook.hasForeignCommand(commands)
		if !foreign {
			if err := edit("--remove-section", hook.section); err != nil {
				return err
			}
		}
	}
	if !supported {
		return nil
	}
	if foreign || conflict {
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

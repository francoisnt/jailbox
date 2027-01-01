package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

type invocation struct {
	command, config string
	args            []string
}

var (
	scalarKeys       = configapi.ScalarKeys
	arrayKeys        = configapi.ArrayKeys
	defaults         = configapi.AllDefaults
	frontendKeys     = configapi.FrontendKeys
	commands         = configapi.FrontendCommands
	options          = configapi.Options
	argumentCommands = configapi.FrontendArguments
)

// Validate the implementation's special cases against the public grammar.
func checkMappings() error {
	for _, m := range []struct {
		name                  string
		declared, implemented []string
	}{
		{"option", options, []string{"--config"}},
		{"argument command", argumentCommands, []string{"exec", "review"}},
		{"command", commands, []string{"init", "--no-editor", "validate", "status", "portal", "shell", "exec", "review", "stop", "reset", "--clean", "--uninstall", "--version", "--help"}},
		{"frontend validator", frontendKeys, []string{"EDITOR"}},
		{"array composition", arrayKeys, []string{"EGRESS_ALLOW", "PROTECTION_ANCHORS", "READONLY_PATHS", "REVIEW_REQUIRED_PATHS", "WRITABLE_PATHS", "GIT_RELAY_ALLOW"}},
	} {
		for _, key := range m.declared {
			if !slices.Contains(m.implemented, key) {
				return fmt.Errorf("%s: missing mapping '%s'", m.name, key)
			}
		}
		for _, key := range m.implemented {
			if !slices.Contains(m.declared, key) {
				return fmt.Errorf("%s: undeclared mapping '%s'", m.name, key)
			}
		}
	}
	return nil
}

func parseArgs(args []string) (invocation, error) {
	var in invocation
	if len(args) > 0 && slices.Contains(options, args[0]) {
		if len(args) < 2 || args[1] == "" || slices.Contains(options, args[1]) || strings.HasPrefix(args[1], "-") && slices.Contains(commands, args[1]) {
			return in, errors.New("--config requires a PATH value")
		}
		in.config = args[1]
		args = args[2:]
	}
	if len(args) == 0 {
		return in, nil
	}
	in.command, in.args = args[0], args[1:]
	if in.command == "--config" {
		return in, errors.New("repeated option: --config")
	}
	if in.config != "" && !slices.Contains([]string{"--no-editor", "validate", "shell", "exec"}, in.command) {
		return in, fmt.Errorf("--config cannot be used with %s", in.command)
	}
	if !slices.Contains(commands, in.command) {
		return in, fmt.Errorf("unknown command %q", in.command)
	}
	if in.command == "review" && len(in.args) > 1 {
		return in, errors.New("Usage: jailbox review [BRANCH]")
	}
	if !slices.Contains(argumentCommands, in.command) && len(in.args) > 0 {
		if slices.Contains(in.args, "--config") {
			return in, errors.New("--config must appear before the command")
		}
		return in, fmt.Errorf("unexpected argument: %s", in.args[0])
	}
	return in, nil
}

func usage(out io.Writer) {
	fmt.Fprintln(out, "Usage: jailbox [--config PATH] [COMMAND]\n\nLaunch in an editor, or use --no-editor for a terminal session.\n--config applies to launch, validate, shell and exec.")
	for _, c := range configapi.Public.Jailbox {
		fmt.Fprintf(out, "  %-16s %s\n", c.Label(), c.Help)
	}
}

type interruption struct{ signal syscall.Signal }

func (i interruption) Error() string { return i.signal.String() }

func main() {
	if err := checkMappings(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	in, err := parseArgs(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		usage(os.Stderr)
		os.Exit(2)
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() { cancel(interruption{(<-signals).(syscall.Signal)}) }()
	err = in.execute(ctx)
	if cause, ok := context.Cause(ctx).(interruption); ok {
		if err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
		}
		os.Exit(128 + int(cause.signal))
	}
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() < 0 {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				os.Exit(128 + int(status.Signal()))
			}
		}
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() >= 0 {
			os.Exit(exit.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func (in invocation) execute(ctx context.Context) error {
	switch in.command {
	case "--help":
		usage(os.Stdout)
		return nil
	case "--version":
		_, err := fmt.Println("jailbox", buildversion.Version)
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	root := filepath.Dir(exe)
	if in.command == "--uninstall" {
		if info, err := os.Stat(filepath.Join(root, ".jailbox-install")); err != nil || !info.Mode().IsRegular() {
			return errors.New("this jailbox is not an installed copy (source checkout?); nothing to uninstall")
		}
		cmd := exec.CommandContext(ctx, "bash", filepath.Join(root, "install.sh"), "--uninstall")
		cmd.Env = append(os.Environ(), "JAILBOX_INSTALL_DIR="+root)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd.Run()
	}
	project, err := os.Getwd()
	if err != nil {
		return err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return err
	}
	if control.MatchString(project) {
		return errors.New("path contains an ASCII control character")
	}
	if in.command == "init" {
		return initialize(ctx, project)
	}
	cli := filepath.Join(root, "jailcore")
	if info, err := os.Lstat(cli); err != nil || !info.Mode().IsRegular() {
		return errors.New("missing or unsafe bundled jailcore. Rebuild the checkout or reinstall jailbox")
	}
	core := func(args ...string) *exec.Cmd {
		cmd := reviewCommand(ctx, cli, project, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		return cmd
	}
	var version bytes.Buffer
	check := core("--version")
	check.Stdout = &version
	if err := check.Run(); err != nil {
		return fmt.Errorf("cannot check bundled jailcore version: %w", err)
	}
	if version.String() != "jailbox "+buildversion.Version+"\n" {
		return errors.New("jailcore version mismatch. Rebuild the checkout or reinstall jailbox")
	}
	switch in.command {
	case "review":
		var branch string
		if len(in.args) > 0 {
			branch = in.args[0]
			if branch == "" {
				return errors.New("the sandbox branch name is empty")
			}
		}
		err := run(ctx, cli, branch, os.Stdin, os.Stdout, os.Stderr)
		if err != nil && ctx.Err() != nil {
			return errors.New("Review interrupted.")
		}
		return err
	case "portal":
		return openPortal(ctx, core("portal"))
	case "status":
		return core("status").Run()
	case "stop", "reset", "--clean":
		if in.command != "stop" {
			warning := "Keep the sandbox Git clone and portal."
			if in.command == "--clean" {
				warning = "Delete the sandbox Git clone, including uncommitted work and unpublished commits."
				portal, err := portalWarning(core("portal"))
				if err != nil {
					return err
				}
				warning += " " + portal
			}
			if _, err := fmt.Fprint(os.Stderr, "Permanently delete all home contents and clear remembered host permissions. ", warning, " Continue? [y/N] "); err != nil {
				return err
			}
			answer, err := readAnswer(ctx, bufio.NewReader(os.Stdin))
			if err != nil || !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
				return errors.New("cancelled")
			}
		}
		if err := core(in.command).Run(); err != nil {
			return err
		}
		if err := forget(project, in.command != "stop"); err != nil {
			return fmt.Errorf("jailcore %s completed, but could not remove frontend state: %w", in.command, err)
		}
		return nil
	}
	var directory string
	var pending bool
	if in.command != "validate" {
		directory, pending, err = confirmProject(ctx, project, core)
		if err != nil {
			return err
		}
	}
	policyError := func(err error) error {
		if pending && (in.command == "shell" || in.command == "exec") {
			return fmt.Errorf("%w\n%s", err, hostinputs.RecoveryAdvice)
		}
		return err
	}
	p, err := loadPolicy(project, in.config)
	if err != nil {
		return policyError(err)
	}
	mode := "headless"
	switch in.command {
	case "":
		mode, err = selectEditor(ctx, p.get("EDITOR"))
	case "exec", "shell":
		mode, err = rememberedMode(project)
	}
	if err != nil {
		return policyError(err)
	}
	env, hosts := p.environment(os.Environ(), mode, os.Stderr)
	invoke := func(stdout io.Writer, args ...string) error {
		cmd := core(args...)
		cmd.Stdout = stdout
		cmd.Env = env
		return cmd.Run()
	}
	if in.command != "" && in.command != "--no-editor" {
		return invoke(os.Stdout, append([]string{in.command}, in.args...)...)
	}
	checksum, err := p.permissions(ctx, project, directory)
	if err != nil {
		return err
	}
	env = append(env, hostinputs.LaunchCheckEnv+"="+string(checksum))
	conn, err := launch(project, mode, p, hosts, invoke, os.Stdout)
	if err != nil || mode == "headless" {
		return err
	}
	err = openEditor(ctx, project, mode, conn)
	if err != nil && ctx.Err() == nil {
		shell := "jailbox shell"
		if in.config != "" {
			shell = "jailbox --config " + reviewprotocol.ShellQuote(in.config) + " shell"
		}
		fmt.Fprintf(os.Stderr, "Could not open %s. The sandbox is running. Connect with %s\n", mode, shell)
	}
	return err
}

func launch(project, mode string, p policy, hosts []string, invoke func(io.Writer, ...string) error, out io.Writer) (connection, error) {
	if err := invoke(out, "up"); err != nil {
		return nil, err
	}
	var records bytes.Buffer
	if err := invoke(&records, "connection-info"); err != nil {
		return nil, err
	}
	conn, err := parseConnection(records.String())
	if err != nil {
		return nil, fmt.Errorf("invalid connection-info: %w", err)
	}
	if conn["project_id"] != projectID(project) {
		return nil, errors.New("project identity changed during launch")
	}
	dir, err := stateDirectory(project, "launch-modes", true)
	if err != nil {
		return nil, err
	}
	if err := saveGrant(dir, filepath.Join(dir, projectID(project)), mode+"\n"); err != nil {
		return nil, err
	}
	if _, err := fmt.Fprint(out, summary(p, conn, hosts)); err != nil {
		return nil, err
	}
	return conn, nil
}

func rememberedMode(project string) (string, error) {
	dir, err := stateDirectory(project, "launch-modes", false)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, projectID(project))
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return "", nil
	}
	if !privatePath(path, 0600) {
		return "", errors.New("unsafe launch mode file")
	}
	data, err := os.ReadFile(path)
	return strings.TrimSuffix(string(data), "\n"), err
}

func removeRecords(project, name string, suffixes ...string) error {
	dir, err := stateDirectory(project, name, false)
	if err != nil {
		return err
	}
	var result error
	for _, suffix := range suffixes {
		path := filepath.Join(dir, projectID(project)+suffix)
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			result = errors.Join(result, err)
		}
	}
	return result
}

func forgetGrants(project string) error {
	return removeRecords(project, "permissions", "-mount", "-setup", "-programs", "-direct")
}

func forget(project string, grants bool) error {
	err := removeRecords(project, "launch-modes", "")
	if grants {
		err = errors.Join(err, forgetGrants(project))
	}
	return err
}

func confirmProject(ctx context.Context, project string, core func(...string) *exec.Cmd) (string, bool, error) {
	cmd := core("project-check")
	cmd.Stdout = nil
	data, err := cmd.Output()
	if err != nil {
		return "", false, err
	}
	status, token, ok := strings.Cut(strings.TrimSuffix(string(data), "\n"), " ")
	if !ok || token == "" || strings.ContainsAny(token, " \n\r\t") {
		return "", false, errors.New("invalid project-check response")
	}
	switch status {
	case "ok", "pending":
		return token, status == "pending", nil
	case "confirm":
	default:
		return "", false, errors.New("invalid project-check response")
	}
	const reason = "This directory differs from the one the sandbox was created for, or its record is missing."
	const recovery = "Put the original checkout back or start fresh with 'jailbox --clean', which deletes unpublished work."
	if _, err := fmt.Fprint(os.Stderr, reason+" Keeping it clears remembered host permissions. Keep using the existing sandbox? [y/N] "); err != nil {
		return "", false, err
	}
	answer, err := readAnswer(ctx, bufio.NewReader(os.Stdin))
	if err != nil || !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		return "", false, errors.New("Cancelled. " + recovery)
	}
	if err := forgetGrants(project); err != nil {
		return "", false, fmt.Errorf("could not clear remembered permissions: %w", err)
	}
	return token, true, core("project-check", token).Run()
}

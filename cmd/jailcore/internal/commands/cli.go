// Package commands owns one machine invocation, including all launch attempts.
package commands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/configuration"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/interruption"
	"golang.org/x/sys/unix"
)

const remote = forwardproto.Project

var version = buildversion.Version

// runtimePaths locates one project's state on the host.
type runtimePaths struct {
	root, dir, generation, ssh, portal string
	relay, forward                     string
}

type machine struct {
	ctx          context.Context
	engine       podman.Mutable
	checkVersion bool
	ops          resources.Operations
	program      string
	project, id  string
	names        compatibility.Names
	paths        runtimePaths
}

func newMachine(ctx context.Context, engine podman.Mutable, checkVersion bool) (*machine, error) {
	project, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	project, err = filepath.EvalSymlinks(project)
	if err != nil {
		return nil, err
	}
	program, err := executable()
	if err != nil {
		return nil, err
	}
	state, err := gitrelay.StateHome()
	if err != nil {
		return nil, err
	}
	id := hostinputs.ProjectID(project)
	dev := configuration.ResourcePrefix(project, id)
	root := state + "/jailbox"
	dir := root + "/projects/" + id
	gen := dir + "/ssh-generation"
	return &machine{
		ctx: ctx, engine: engine, checkVersion: checkVersion, ops: resources.New(engine, (*exec.Cmd).Run, os.Stdout),
		project: project, program: program, id: id,
		names: compatibility.Names{
			Dev: dev, Proxy: dev + "-proxy", Network: dev + "-net", Home: dev + "-home",
		},
		paths: runtimePaths{
			root: root, portal: root + "/portals/" + dev,
			dir: dir, generation: gen, ssh: gen + "/ssh_config",
			relay: dir + "/git-relay", forward: dir + "/forwarding",
		},
	}, nil
}

func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}

func printVersion(*machine, []string) error {
	program, err := executable()
	if err != nil {
		return err
	}
	stamp := filepath.Join(filepath.Dir(program), "VERSION")
	info, err := os.Lstat(stamp)
	if !os.IsNotExist(err) || version != "dev" {
		if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(version)+1) {
			return errors.New("invalid jailbox version stamp")
		}
		data, err := os.ReadFile(stamp)
		if err != nil || string(data) != version+"\n" {
			return errors.New("invalid jailbox version stamp")
		}
	}
	_, err = fmt.Println("jailbox", version)
	return err
}

type versionPolicy uint8

const (
	exempt versionPolicy = iota + 1
	requireMinimum
)

type handler struct {
	run     func(*machine, []string) error
	version versionPolicy
}

func handlers() map[string]handler {
	return map[string]handler{
		"--version":       {printVersion, exempt},
		"--help":          {func(*machine, []string) error { return usage(os.Stdout) }, exempt},
		"config-schema":   {schema, exempt},
		"up":              {up, requireMinimum},
		"validate":        {validate, exempt},
		"status":          {status, exempt},
		"portal":          {portal, exempt},
		"stop":            {func(m *machine, _ []string) error { return m.teardown("stop") }, exempt},
		"reset":           {func(m *machine, _ []string) error { return m.teardown("reset") }, exempt},
		"--clean":         {func(m *machine, _ []string) error { return m.teardown("--clean") }, exempt},
		"ssh-config":      {func(m *machine, _ []string) error { return m.ops.Instructions(m.ctx, m.target()) }, exempt},
		"project-check":   {projectCheck, exempt},
		"review-prepare":  {reviewPrepare, exempt},
		"review-apply":    {reviewApply, exempt},
		"exec":            {execute, requireMinimum},
		"shell":           {shell, requireMinimum},
		"connection-info": {connection, exempt},
	}
}

func checkHandlers(h map[string]handler) error {
	for _, name := range configapi.CoreCommands {
		if h[name].run == nil {
			return fmt.Errorf("command handlers: missing mapping '%s'", name)
		}
		if h[name].version != exempt && h[name].version != requireMinimum {
			return fmt.Errorf("command handlers: missing Podman version policy for %q", name)
		}
	}
	if len(h) != len(configapi.CoreCommands) {
		return errors.New("undeclared command handler")
	}
	return nil
}

func usage(out io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Usage: jailcore [%s]\n\nLaunch this project inside a hardened jailbox container.\n\nOptions:\n", strings.Join(configapi.CoreCommands, "|"))
	for _, c := range configapi.Public.Jailcore {
		fmt.Fprintf(&b, "  %-14s %s\n", c.Label(), c.Help)
	}
	_, err := io.WriteString(out, b.String())
	return err
}

func schema(*machine, []string) error {
	var b strings.Builder
	for _, key := range configapi.ScalarKeys {
		fmt.Fprintln(&b, key+"\tscalar")
	}
	for _, key := range configapi.ArrayKeys {
		fmt.Fprintln(&b, key+"\tarray")
	}
	_, err := fmt.Print(b.String())
	return err
}

type failure struct {
	code int
	err  error
}

func (f failure) Error() string { return f.err.Error() }

func preserve(err error) error {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code := exit.ExitCode()
		if code < 0 {
			code = 128 + int(exit.Sys().(syscall.WaitStatus).Signal())
		}
		return failure{code, err}
	}
	return err
}

// exitStatus reports an interruption that preceded the failure as 128 plus
// the signal. Call it before cleanup, so a later signal cannot replace the
// status of the original failure.
func exitStatus(ctx context.Context, err error) int {
	if status, ok := interruption.ExitStatus(ctx); ok {
		return status
	}
	var f failure
	if errors.As(err, &f) {
		return f.code
	}
	return 1
}

func Run(args []string) int {
	h := handlers()
	if err := checkHandlers(h); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	unknown := len(args) > 0 && h[args[0]].run == nil
	if len(args) == 0 || unknown || len(args) > 1 && !slices.Contains(configapi.CoreArguments, args[0]) {
		if unknown {
			fmt.Fprintf(os.Stderr, "Error: unknown command %q\n", args[0])
		} else if len(args) > 1 {
			fmt.Fprintln(os.Stderr, "Error: unexpected argument:", args[1])
		}
		usage(os.Stderr)
		return 2
	}
	ctx, stop := interruption.Notify()
	defer stop()
	var m *machine
	var err error
	switch args[0] {
	case "--help", "--version", "config-schema":
	default:
		m, err = newMachine(ctx, podman.CLI{}, h[args[0]].version == requireMinimum)
	}
	if err == nil {
		err = h[args[0]].run(m, args[1:])
	}
	if err == nil {
		return 0
	}
	var status gitrelay.ExitStatus
	if errors.As(err, &status) {
		return int(status)
	}
	code := exitStatus(ctx, err)
	fmt.Fprintln(os.Stderr, "Error:", err)
	// A refusal can precede configuration loading or inventory. Once SSH
	// starts it replaces this process, so remote exit codes never get advice.
	if m != nil && (args[0] == "shell" || args[0] == "exec") && m.boundary() == nil && resources.CheckPath(ctx, m.paths.dir) == nil {
		if c, e := projectidentity.Inspect(m.paths.dir, m.project); e == nil && !c.Changed && c.Pending {
			fmt.Fprintln(os.Stderr, hostinputs.RecoveryAdvice)
		}
	}
	return code
}

func reviewPrepare(m *machine, args []string) error {
	if len(args) > 1 {
		return failure{2, errors.New("Usage: jailcore review-prepare [BRANCH]")}
	}
	var branch string
	if len(args) == 1 {
		branch = args[0]
		if branch == "" {
			return errors.New("the sandbox branch name is empty")
		}
	}
	return gitrelay.PrepareReview(m.ctx, m.paths.relay, m.project, branch)
}

func reviewApply(m *machine, args []string) error {
	if len(args) != 3 {
		return failure{2, errors.New("Usage: jailcore review-apply BRANCH CANDIDATE TOKEN")}
	}
	return gitrelay.ApplyReview(m.ctx, m.paths.relay, m.project, gitrelay.ReviewRequest{
		Branch: args[0], Candidate: args[1], Token: args[2],
	})
}

func (m *machine) inventory() inventory.Inventory { return inventory.New(m.ctx, m.engine) }
func (m *machine) targets() []inventory.Target {
	targets := []inventory.Target{inventory.Container(m.names.Dev), inventory.Container(m.names.Proxy)}
	for _, name := range m.names.Networks() {
		targets = append(targets, inventory.Network(name))
	}
	return append(targets, inventory.Volume(m.names.Home))
}

func require(names ...string) error {
	for _, name := range names {
		if _, err := exec.LookPath(name); err != nil {
			return errors.New("required command not found: " + name)
		}
	}
	return nil
}

func status(m *machine, _ []string) error {
	if err := require("podman"); err != nil {
		return err
	}
	result, err := m.inventory().Status(m.names.Dev, m.targets())
	if err != nil {
		return err
	}
	_, err = fmt.Println(result)
	return err
}

func (m *machine) sshArgs(frame string) []string {
	return []string{"ssh", "-F", m.paths.ssh, "-T", m.names.Dev, "/usr/local/lib/jailbox/jailbox-container " + version + " exec " + remote + " " + frame}
}

func (m *machine) attachSSH(args []string) error {
	if _, err := m.attach(); err != nil {
		return err
	}
	path, err := exec.LookPath("ssh")
	if err != nil {
		return err
	}
	if err = m.ctx.Err(); err != nil {
		return err
	}
	return syscall.Exec(path, args, os.Environ())
}

func execute(m *machine, args []string) error {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	if len(args) == 0 || args[0] == "" {
		return failure{2, errors.New("jailbox exec requires a command")}
	}
	frame, err := argv.Encode("jailbox exec", args)
	if err != nil {
		return err
	}
	return m.attachSSH(m.sshArgs(frame))
}

func shell(m *machine, _ []string) error {
	for _, fd := range []int{0, 1} {
		if _, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ); err != nil {
			return errors.New("jailbox shell requires a terminal on both stdin and stdout")
		}
	}
	return m.attachSSH([]string{"ssh", "-F", m.paths.ssh, "-tt", "--", m.names.Dev, "cd " + remote + " && exec bash -il"})
}

func connection(m *machine, _ []string) error {
	s, err := m.attach()
	if err != nil {
		return err
	}
	records, err := s.connectionRecords(configapi.Public.Outputs["connection-info"].Fields)
	if err != nil {
		return err
	}
	_, err = io.WriteString(os.Stdout, records)
	return err
}

func (s *sandbox) connectionRecords(fields []configapi.Field) (string, error) {
	values := map[string]string{
		"ssh_config": s.paths.ssh, "ssh_host": s.names.Dev, "remote_path": remote,
		"project_id": s.id, "proxy_url": s.route.proxyURL, "git_relay": s.mode(),
		"ephemeral_home": s.Scalars["EPHEMERAL_HOME"],
	}
	var records strings.Builder
	for _, field := range fields {
		value, ok := values[field.Name]
		if !ok {
			return "", fmt.Errorf("missing connection-info mapping for %s", field.Name)
		}
		fmt.Fprintf(&records, "%s\t%s\x00", field.Name, value)
		delete(values, field.Name)
	}
	if len(values) != 0 {
		return "", errors.New("undeclared connection-info mapping")
	}
	return records.String(), nil
}

func portal(m *machine, _ []string) error {
	exists, err := resources.PortalExists(m.paths.portal)
	if err != nil {
		return err
	}
	if !exists {
		return failure{configapi.NoPortal, errors.New("no portal folder. Launch jailbox first")}
	}
	_, err = fmt.Println(m.paths.portal)
	return err
}

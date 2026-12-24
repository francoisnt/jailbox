package commands

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/host/core/internal/fault"
	"github.com/francoisnt/jailbox/host/core/internal/gitrelay"
	"github.com/francoisnt/jailbox/host/core/internal/readiness"
	"github.com/francoisnt/jailbox/host/core/internal/resources"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

// Transport control changes the process working directory to use short Unix
// socket names. Keep that state and its service lifetime in a separate process.
func (m *machine) transport(input, op string, args ...string) (string, error) {
	if err := m.ctx.Err(); err != nil {
		return "", err
	}
	program := m.root + "/libexec/jailbox-core"
	if info, err := os.Lstat(program); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("missing or unsafe forwarding program")
	}
	cmd := exec.Command(program, append([]string{version, op}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	cmd.Stderr = os.Stderr
	var out strings.Builder
	cmd.Stdout = &out
	run := cmd.Run
	switch op {
	case "retire", "publish", "start":
		run = func() error { return fault.Do(op, cmd.Run) }
	}
	err := run()
	return strings.TrimSuffix(out.String(), "\n"), err
}

func (s *sandbox) describe() (string, error) {
	return s.transport("", "describe", s.project, s.root, s.git)
}

func (m *machine) quiesce() error {
	if missing(m.relay) {
		return nil
	}
	return fault.Do("git-quiesce", func() error { return gitrelay.Quiesce(m.ctx, m.relay, os.Stderr) })
}

func (m *machine) retire() error {
	present, err := resources.ForwardingExists(m.ctx, m.dir)
	if err != nil {
		return err
	}
	if present {
		if _, err = m.transport("", "retire", m.forward); err != nil {
			return err
		}
	}
	return m.quiesce()
}

func validProof(value string) bool {
	return len(value) == 64 && strings.Trim(value, "0123456789abcdef") == ""
}

func (s *sandbox) forwardHealth(deferProof bool) error {
	id, err := resources.Receipt(s.ctx, s.generation)
	if err != nil {
		return err
	}
	response, err := s.transport("", "check", s.forward, id)
	if err != nil {
		return err
	}
	challenge, expected, _ := strings.Cut(response, " ")
	if !validProof(challenge) || !validProof(expected) {
		return errors.New("invalid forwarding challenge")
	}
	proof := readiness.Proof{Challenge: challenge, Expected: expected}
	if deferProof {
		s.proof = &proof
		return nil
	}
	var b readiness.Batch
	b.Proof(proof)
	return s.ops.Batch(s.ctx, s.target(), b)
}

func (s *sandbox) checkForwarding() error {
	present, err := resources.ForwardingExists(s.ctx, s.dir)
	if err != nil {
		return err
	}
	needed := s.git != "" && s.devState != "absent"
	switch {
	case !present && !needed:
		return nil
	case present && !needed:
		return s.refuse("orphaned host forwarding state")
	case present && s.devState == "running":
		if err = s.forwardHealth(!s.egress() || s.proxyState == "running"); err != nil {
			return s.refuse(forwardingFailure)
		}
		return nil
	case present && (s.devState == "stopped" || s.devState == "exited"):
		if _, err = s.transport("", "recovery-plan", s.forward, s.git, s.project); err == nil {
			s.recovery = true
			return nil
		}
	}
	return s.refuse("host forwarding is unavailable for the current container generation")
}

func (l *launch) storage() error {
	home, err := l.inventory().Storage(l.home)
	if err != nil {
		return err
	}
	_, err = l.transport(l.manifest, "storage", home)
	return err
}

func (l *launch) publish() error {
	l.forwarding = true
	_, err := l.transport(l.manifest, "publish", l.project, l.forward, l.git)
	return err
}

func (l *launch) prepareRelay() error {
	if l.git == "" {
		return l.quiesce()
	}
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	fresh := missing(l.relay)
	if fresh {
		if err := fault.Do("relay-directory", func() error {
			if err := os.Mkdir(l.relay, 0700); err != nil {
				return err
			}
			l.paths = append(l.paths, l.relay)
			return nil
		}); err != nil {
			return err
		}
	}
	if missing(l.source()) {
		l.paths = append(l.paths, l.source())
	}
	if err := fault.Do("git-clone", func() error {
		return gitrelay.PrepareSandboxClone(l.ctx, l.relay, l.git, l.project, os.Stderr, l.Arrays["HIDDEN_PATHS"]...)
	}); err != nil {
		return err
	}
	receipt := l.relay + "/review-registration"
	if !fresh && missing(receipt) {
		l.paths = append(l.paths, receipt)
	}
	declarations, err := pathpolicy.ReadPolicy(strings.NewReader(l.policy.Publication))
	if err != nil {
		return err
	}
	allow, err := hostinputs.ParseAllow(l.Arrays["GIT_RELAY_ALLOW"])
	if err != nil {
		return err
	}
	core := l.root + "/libexec/jailbox-core"
	settings := gitrelay.LaunchSettings{ExpectedScope: l.scope, Mode: gitrelay.Mode(l.mode()), ProjectConfig: l.Scalars["GIT_RELAY_PROJECT_CONFIG"] == "true", Allow: allow, ProjectID: l.id, Container: l.dev, SSHConfig: l.ssh, ServerDir: l.generation + "/server", Core: core, Policy: declarations.PathPolicy}
	if err = fault.Do("git-prepare", func() error {
		var e error
		l.commit, e = gitrelay.PrepareLaunch(l.ctx, l.relay, l.git, l.project, settings, os.Stderr)
		return e
	}); err != nil {
		return err
	}
	found, _ := exec.LookPath("git-remote-jailbox")
	resolved, _ := filepath.EvalSymlinks(found)
	if resolved != core {
		fmt.Fprintf(os.Stderr, "Warning: git-remote-jailbox is not on PATH, so host Git cannot fetch the jailbox remote. Install jailbox with its installer, or add a directory containing a git-remote-jailbox link to %s to PATH.\n", core)
	}
	return nil
}

func (l *launch) startForwarding() error {
	if !l.recovery {
		if err := l.ops.ConfigureGit(l.ctx, version, l.dev); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 3 {
				l.collision = true
				return err
			}
			return errors.New("could not synchronize sandbox Git remotes; check the clone .git/config")
		}
	}
	id, err := resources.Receipt(l.ctx, l.generation)
	if err != nil {
		return err
	}
	mounts, err := l.inventory().Mounts(l.dev)
	if err != nil {
		return err
	}
	if _, err = l.transport(mounts, "start", l.forward, id, l.ssh, l.dev); err != nil {
		return err
	}
	if _, err = l.transport("", "wait-forwarding", l.forward, id, l.ssh, l.dev); err != nil {
		return l.refuse("host forwarding did not become ready")
	}
	return nil
}

func (l *launch) reconcile() {
	if l.git != "" && l.ops.ReconcilePermissions(l.ctx, version, l.dev) != nil {
		fmt.Fprintln(os.Stderr, "Warning: could not reconcile sandbox project file permissions.")
	}
}

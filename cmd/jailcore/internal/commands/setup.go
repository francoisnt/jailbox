package commands

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/processexit"
)

func (l *launch) stageSetup() error {
	recipient := l.paths.generation + "/server/home-setup"
	if err := fault.Do("setup-recipient", func() error {
		f, err := os.OpenFile(recipient, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0500)
		if err != nil {
			return err
		}
		err = l.Stage(l.project, "HOME_SETUP_SCRIPT", f)
		return errors.Join(err, f.Close())
	}); err != nil {
		return err
	}
	public, err := os.ReadFile(l.paths.generation + "/key.pub")
	if err != nil {
		return err
	}
	l.home.id = fmt.Sprintf("%x", sha256.Sum256(public))
	if l.Scalars["SETUP_INPUT_SCRIPT"] == "" {
		return nil
	}
	f, err := os.CreateTemp(l.paths.dir, ".setup-provider.")
	if err != nil {
		return err
	}
	l.home.provider = f.Name()
	if err = l.Stage(l.project, "SETUP_INPUT_SCRIPT", f); err == nil {
		err = f.Chmod(0700)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	digest, err := l.inputDigest(hostinputs.SetupScripts{Provider: l.home.provider, Recipient: recipient})
	if err != nil {
		return err
	}
	if digest != l.permissions.verified {
		return errors.New("setup input or recipient changed during launch")
	}
	return nil
}

func setupFailure(key string, err error) error {
	var f failure
	if errors.As(preserve(err), &f) {
		return failure{f.code, fmt.Errorf("%s failed (exit %d).", key, f.code)}
	}
	return fmt.Errorf("%s failed: %w", key, err)
}

// Unlink before starting the provider. The recipient inherits only the
// read descriptor, and only after a successful provider exit.
func (l *launch) provide() (*os.File, error) {
	out, err := os.CreateTemp(l.paths.dir, ".setup-input.")
	if err != nil {
		return nil, err
	}
	defer out.Close()
	in, err := os.Open(out.Name())
	if remove := os.Remove(out.Name()); remove != nil {
		if in != nil {
			in.Close()
		}
		return nil, remove
	}
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(l.home.provider)
	cmd.Dir = l.project
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err = l.ctx.Err(); err == nil {
		err = cmd.Start()
	}
	if err == nil {
		pid := cmd.Process.Pid
		err = processexit.WaitContext(l.ctx, pid, func() error { return syscall.Kill(-pid, syscall.SIGKILL) })
		// Preserve a failing provider's status. A clean exit cannot clear cancellation.
		if waitErr := cmd.Wait(); waitErr != nil {
			err = waitErr
		}
	}
	if err != nil {
		in.Close()
		return nil, setupFailure("SETUP_INPUT_SCRIPT", err)
	}
	if err = out.Close(); err != nil {
		in.Close()
		return nil, err
	}
	return in, nil
}

func (l *launch) setup() (result error) {
	l.home.active = true
	defer func() {
		if l.ctx.Err() != nil {
			result = errors.New("home setup was interrupted.")
		}
	}()
	args := l.sshArgs(l.home.frame)
	cmd := exec.CommandContext(l.ctx, args[0], args[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if l.home.provider != "" {
		in, err := l.provide()
		if err != nil {
			return err
		}
		defer in.Close()
		cmd.Stdin = in
		if err = os.Remove(l.home.provider); err != nil {
			return err
		}
		l.home.provider = ""
	}
	if err := l.ctx.Err(); err != nil {
		return err
	}
	l.home.retain = l.Scalars["EPHEMERAL_HOME"] != "true"
	if err := fault.Do("setup-execution", cmd.Run); err != nil {
		return setupFailure("HOME_SETUP_SCRIPT", err)
	}
	record := l.paths.dir + "/home-setup-complete"
	if info, err := os.Lstat(record); err == nil && !info.Mode().IsRegular() || err != nil && !os.IsNotExist(err) {
		return errors.New("unsafe home setup completion path")
	}
	f, err := os.CreateTemp(l.paths.dir, ".home-setup-complete.")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(f.Name()); err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "Error: could not remove temporary home setup material:", err)
		}
	}()
	_, err = fmt.Fprintln(f, l.home.id)
	if closeErr := f.Close(); err != nil {
		return err
	} else if closeErr != nil {
		return closeErr
	}
	if err = fault.Do("setup-record-publication", func() error { return os.Rename(f.Name(), record) }); err != nil {
		return err
	}
	l.home.active = false
	return nil
}

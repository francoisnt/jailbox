package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/francoisnt/jailbox/internal/processexit"
	"golang.org/x/sys/unix"
)

type transferContextKey struct{}

// Only the lock holder creates process groups. In particular proc-receive
// and the Git processes it starts remain in receive-pack's group.
func superviseTransfers(ctx context.Context, lock *os.File) context.Context {
	return context.WithValue(ctx, transferContextKey{}, lock)
}

type relayCommand struct {
	*exec.Cmd
	ctx context.Context
	// Where Git writes, when that is not its working directory.
	destination string
}

func newRelayCommand(ctx context.Context, path string, args ...string) *relayCommand {
	if _, ok := ctx.Value(transferContextKey{}).(*os.File); ok {
		cmd := exec.Command(path, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		return &relayCommand{Cmd: cmd, ctx: ctx}
	}
	return &relayCommand{Cmd: exec.CommandContext(ctx, path, args...), ctx: ctx}
}

func (cmd *relayCommand) Run() error {
	lock, supervised := cmd.ctx.Value(transferContextKey{}).(*os.File)
	if !supervised {
		return cmd.Cmd.Run()
	}
	if err := cmd.ctx.Err(); err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	exited := make(chan error, 1)
	go func() { exited <- processexit.Wait(pid) }()
	var err error
	select {
	case err = <-exited:
		if cmd.ctx.Err() != nil || err != nil {
			drainRelayGroup(pid, lock, nil, relayGroupLive, stopRelayGroup, time.Sleep)
		}
	case <-cmd.ctx.Done():
		// Check the entire group before waiting for the leader: the leader
		// itself may be stuck in kernel I/O after SIGKILL.
		err = drainRelayGroup(pid, lock, exited, relayGroupLive, stopRelayGroup, time.Sleep)
	}
	waitErr := cmd.Wait()
	return errors.Join(cmd.ctx.Err(), err, waitErr)
}

// The private lock file doubles as a shutdown status, visible even after
// the client's stderr pipe is gone. Never report raw process-list errors.
// If inspection fails, waiting callers can fail without disturbing this
// lock holder. The holder must retain the lock until inspection succeeds.
func drainRelayGroup(pid int, lock *os.File, exited <-chan error, inspect func(int) (bool, error), stop func(int), pause func(time.Duration)) error {
	started := time.Now()
	var previous shutdownStatus
	var exitErr error
	defer lock.Truncate(0)
	for {
		if exited != nil {
			select {
			case exitErr = <-exited:
				exited = nil
			default:
			}
		}
		// The unreaped leader reserves this process-group ID.
		stop(pid)
		live, err := inspect(pid)
		if err == nil && !live && exited == nil {
			return exitErr
		}
		status := shutdownWaiting
		delay := 20 * time.Millisecond
		stalled := time.Since(started) >= lockWaitNotice
		if err != nil {
			status = shutdownUnverified
		}
		if err != nil || stalled {
			// A prolonged host failure does not need a busy process scan.
			delay = time.Second
		}
		if (previous != "" || err != nil || stalled) && status != previous {
			writeShutdownStatus(lock, status, pid)
			previous = status
		}
		pause(delay)
	}
}

func stopRelayGroup(pid int) {
	_ = unix.Kill(-pid, unix.SIGKILL)
}

func (cmd *relayCommand) Output() ([]byte, error) {
	if _, ok := cmd.ctx.Value(transferContextKey{}).(*os.File); !ok {
		return cmd.Cmd.Output()
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err
}

func (cmd *relayCommand) CombinedOutput() ([]byte, error) {
	if _, ok := cmd.ctx.Value(transferContextKey{}).(*os.File); !ok {
		return cmd.Cmd.CombinedOutput()
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

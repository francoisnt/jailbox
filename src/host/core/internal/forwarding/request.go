package forwarding

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/francoisnt/jailbox/host/core/internal/gitrelay"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"golang.org/x/sys/unix"
)

func request(generation string, matchingLimit time.Duration) error {
	// startRequest passes the connection as descriptor 3 and the service
	// lifetime pipe as 4.
	unix.CloseOnExec(3)
	unix.CloseOnExec(4)
	socket := os.NewFile(3, "forwarding request")
	conn, err := net.FileConn(socket)
	socket.Close()
	if err != nil {
		return err
	}
	defer conn.Close()
	// The worker stays in the command's group but must not terminate in
	// response to signals forwarded to that group. The service lifetime pipe
	// and request connection independently own cancellation.
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lifetime := os.NewFile(4, "forwarding service lifetime")
	go func() {
		var byteRead [1]byte
		lifetime.Read(byteRead[:])
		lifetime.Close()
		cancel()
	}()
	go func() {
		<-ctx.Done()
		conn.Close()
	}()
	conn.SetDeadline(time.Now().Add(4 * time.Second))
	kind, directory, err := forwardproto.Receive(conn, forwardproto.DirectoryLimit)
	if err != nil {
		return refusal(conn, err)
	}
	saved, err := loadManifest()
	if err != nil {
		return refusal(conn, err)
	}
	declaration, ok := requestTypes[kind]
	if !ok || declaration.handle == nil {
		return refusal(conn, errors.New("expected forwarding working directory"))
	}
	return declaration.handle(ctx, conn, directory, saved, generation, matchingLimit)
}

func probeRequest(conn net.Conn, payload []byte, saved manifest, generation string) error {
	if !generationID.Match(payload) {
		return refusal(conn, errors.New("invalid forwarding probe"))
	}
	return forwardproto.Send(conn, 'P', saved.probeResponse(generation, payload))
}

func commandRequest(ctx context.Context, conn net.Conn, directory []byte, saved manifest, _ string, matchingLimit time.Duration) error {
	kind, frame, err := forwardproto.Receive(conn, argv.Limit)
	if err != nil {
		return refusal(conn, err)
	}
	if kind != 'A' {
		return refusal(conn, errors.New("expected forwarding arguments"))
	}
	args, err := argv.Decode(string(frame))
	if err != nil {
		return refusal(conn, err)
	}
	contents, err := os.ReadFile(policyFile)
	if err != nil {
		return refusal(conn, err)
	}
	if hash(contents) != saved.Hash {
		return refusal(conn, errors.New("forwarding policy snapshot has changed"))
	}
	// The request process has no child at this point. A wall clock limit
	// covers policy compilation, matching and directory validation.
	// On expiry, refuse so the client knows the command never ran.
	timeout := errors.New("forwarding policy matching timed out")
	deadline := time.Now().Add(matchingLimit)
	timer := time.AfterFunc(time.Until(deadline), func() {
		conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
		refusal(conn, timeout)
		os.Exit(1)
	})
	finishChecks := func() error {
		if !timer.Stop() {
			// The expired timer sends the refusal and ends this process.
			select {}
		}
		// Stop can win against a delayed timer callback after the deadline.
		if !time.Now().Before(deadline) {
			return timeout
		}
		return nil
	}
	stateDir, stateErr := unix.Getwd()
	rules, err := compilePolicy(string(contents), nil)
	if err != nil {
		if timeoutErr := finishChecks(); timeoutErr != nil {
			return refusal(conn, timeoutErr)
		}
		return refusal(conn, err)
	}
	matchErr := rules.authorize(args)
	resolved, resolveErr := rules.resolve(args)
	directoryErr := saved.enterProject(string(directory))
	path := string(saved.Executables[args[0]])
	var executableErr error
	if rules.hasRules(args[0]) {
		info, statErr := os.Stat(path)
		if path == "" || statErr != nil || !info.Mode().IsRegular() || unix.Access(path, unix.X_OK) != nil {
			executableErr = errors.New("host executable could not start: unavailable")
		}
	}
	if err := finishChecks(); err != nil {
		return refusal(conn, err)
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	matched := matchErr == nil
	if stateErr == nil && (matched || errors.Is(matchErr, errUnmatched)) && (resolved.log == "all" || (resolved.log == "unmatched" && !matched)) {
		logMatch(filepath.Dir(stateDir), string(directory), args, matched)
	}
	// Eligibility is distinct from errors: an unmatched or hidden request
	// must not hide a failed pre-execution check.
	for _, checkErr := range []error{resolveErr, executableErr, directoryErr, matchErr} {
		if checkErr != nil && !errors.Is(checkErr, errHiddenDirectory) && !errors.Is(checkErr, errUnmatched) {
			return refusal(conn, checkErr)
		}
	}
	if directoryErr != nil || matchErr != nil {
		reason := directoryErr
		if reason == nil {
			reason = matchErr
		}
		if resolved.fallback {
			return forwardproto.Send(conn, 'L', []byte(reason.Error()))
		}
		return refusal(conn, reason)
	}
	if ctx.Err() != nil {
		return nil
	}

	// This process is the live group leader. The child inherits its pinned
	// current directory and group. Only the executable pathname is mapped.
	unix.Umask(saved.Umask)
	cmd := &exec.Cmd{Path: path, Args: resolved.args}
	return execute(ctx, conn, cmd)
}

// relayRequest serves a Git relay transfer. It bypasses the command policy,
// the project directory check and local fallback: the payload selects only
// the Git service and a remote name, which the transfer checks against the
// launch's own record. The transfer owns its locks and supervises its Git
// groups independently of the forwarding worker's bounded shutdown.
func relayRequest(ctx context.Context, conn net.Conn, payload []byte, saved manifest) error {
	// Relay activation belongs to this forwarding service's launch, not
	// persistent clone/cache state that may survive an off-mode launch.
	if len(saved.RelayGit) == 0 {
		return refusal(conn, errors.New("the Git relay is not active for this sandbox"))
	}
	service, selection, ok := bytes.Cut(payload, []byte{0})
	remote, haves, hasHaves := bytes.Cut(selection, []byte{0})
	if !ok || (string(service) != "git-upload-pack" && string(service) != "git-receive-pack") ||
		len(remote) == 0 || len(remote) > 1024 || bytes.ContainsFunc(remote, func(r rune) bool { return r < 32 || r == 127 }) ||
		hasHaves && (string(remote) != forwardproto.CheckRemote || string(service) != "git-receive-pack" || bytes.Contains(haves, []byte{0})) {
		return refusal(conn, errors.New("invalid Git relay request"))
	}
	stateDir, err := unix.Getwd()
	if err != nil {
		return refusal(conn, err)
	}
	relayDir := filepath.Join(filepath.Dir(stateDir), "git-relay")
	if _, err := os.Lstat(filepath.Join(relayDir, "manifest.json")); err != nil {
		return refusal(conn, errors.New("the Git relay is not active for this sandbox"))
	}
	self, err := os.Executable()
	if err != nil {
		return refusal(conn, err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		return err
	}
	admission, err := admitRelay(ctx, relayDir, saved)
	if err != nil {
		return refusal(conn, err)
	}
	defer admission.Close()
	lifetime, writer, err := os.Pipe()
	if err != nil {
		return refusal(conn, err)
	}
	defer lifetime.Close()
	defer writer.Close()
	// Even a forced termination of the forwarding worker closes this pipe.
	// Keep the lock-owning transfer out of the worker's kill group.
	cmd := &exec.Cmd{
		Path: self, Args: []string{self, buildversion.Version, "git-transfer", relayDir, string(remote), string(service)},
		ExtraFiles: []*os.File{lifetime, admission}, SysProcAttr: &syscall.SysProcAttr{Setpgid: true},
	}
	if hasHaves {
		cmd.Args = append(cmd.Args, string(haves))
	}
	return executeRequest(ctx, conn, cmd, writer)
}

func admitRelay(ctx context.Context, relayDir string, saved manifest) (*os.File, error) {
	admission, err := gitrelay.BeginTransfer(ctx, relayDir)
	if err != nil {
		return nil, err
	}
	// Retirement removes the old private manifest before taking the
	// exclusive transfer lock. Check the original service after admission.
	if err := verifyRelayService(saved); err != nil {
		admission.Close()
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		admission.Close()
		return nil, err
	}
	return admission, nil
}

func refusal(conn net.Conn, err error) error {
	return forwardproto.Send(conn, 'F', []byte(err.Error()))
}

func cancelGroup() {
	// The worker is still alive, so this group ID cannot have been reused.
	unix.Kill(-os.Getpid(), unix.SIGTERM)
	time.Sleep(terminationGrace)
	unix.Kill(-os.Getpid(), unix.SIGKILL)
}

func execute(ctx context.Context, conn net.Conn, cmd *exec.Cmd) error {
	return executeRequest(ctx, conn, cmd, nil)
}

// relayLifetime is nil for ordinary forwarded commands. A relay transfer
// has its own cancellation supervisor; closing its lifetime pipe requests
// shutdown without killing the lock holder.
func executeRequest(ctx context.Context, conn net.Conn, cmd *exec.Cmd, relayLifetime *os.File) error {
	inputRead, input, err := os.Pipe()
	if err != nil {
		return refusal(conn, err)
	}
	defer inputRead.Close()
	defer input.Close()
	stdout, stdoutWrite, err := os.Pipe()
	if err != nil {
		return refusal(conn, err)
	}
	defer stdout.Close()
	defer stdoutWrite.Close()
	stderr, stderrWrite, err := os.Pipe()
	if err != nil {
		return refusal(conn, err)
	}
	defer stderr.Close()
	defer stderrWrite.Close()

	cmd.Stdin, cmd.Stdout, cmd.Stderr = inputRead, stdoutWrite, stderrWrite
	if err := cmd.Start(); err != nil {
		var pathError *os.PathError
		if errors.As(err, &pathError) {
			err = pathError.Err
		}
		return refusal(conn, fmt.Errorf("host executable could not start: %w", err))
	}
	inputRead.Close()
	stdoutWrite.Close()
	stderrWrite.Close()
	if err := forwardproto.Send(conn, 'S', nil); err != nil {
		if relayLifetime != nil {
			relayLifetime.Close()
			input.Close()
			stdout.Close()
			stderr.Close()
			cmd.Wait()
		} else {
			cancelGroup()
		}
		return err
	}

	var lock sync.Mutex
	send := func(kind byte, data []byte) error {
		lock.Lock()
		defer lock.Unlock()
		return forwardproto.Send(conn, kind, data)
	}
	var credited atomic.Bool
	inputChunks := make(chan []byte, 1)
	go pushInput(conn, input, send, inputChunks, &credited)
	disconnected := make(chan struct{})
	go func() {
		readInput(conn, inputChunks, &credited, func(sig syscall.Signal) error {
			if relayLifetime != nil {
				return cmd.Process.Signal(sig)
			}
			return unix.Kill(-os.Getpid(), sig)
		})
		close(disconnected)
	}()

	var outputs sync.WaitGroup
	for _, output := range []struct {
		kind byte
		pipe *os.File
	}{{'O', stdout}, {'E', stderr}} {
		outputs.Go(func() {
			chunk := make([]byte, forwardproto.Chunk)
			for {
				n, err := output.pipe.Read(chunk)
				if n > 0 {
					if err := send(output.kind, chunk[:n]); err != nil {
						conn.Close()
						return
					}
				}
				if err != nil {
					if err != io.EOF {
						conn.Close()
					}
					return
				}
			}
		})
	}

	result := make(chan []byte, 1)
	finished := make(chan struct{})
	go func() {
		cmd.Wait()
		close(finished)
		outputs.Wait()
		status := cmd.ProcessState.Sys().(syscall.WaitStatus)
		if status.Signaled() {
			name := forwardproto.SignalName(status.Signal())
			if name == "" {
				name = "UNKNOWN"
			}
			result <- []byte(name)
		} else {
			result <- []byte{byte(status.ExitStatus())}
		}
	}()

	// readInput closes the connection on disconnect. Track that closure
	// independently of output so a silent program also gets canceled.
	select {
	case <-ctx.Done():
	case <-disconnected:
	case status := <-result:
		if ctx.Err() == nil && send('X', status) == nil {
			return nil
		}
	}
	if relayLifetime != nil {
		relayLifetime.Close()
		// Close the client output path before waiting; no disconnected
		// client can keep the transfer blocked on protocol output.
		conn.Close()
		input.Close()
		stdout.Close()
		stderr.Close()
		// Normally reap the supervisor here. If service retirement forces
		// this worker to exit first, the admission lock still protects it.
		<-finished
		return nil
	}
	cancelGroup()
	return nil
}

func pushInput(conn net.Conn, input *os.File, send func(byte, []byte) error, chunks <-chan []byte, credited *atomic.Bool) {
	defer input.Close()
	for {
		credited.Store(true)
		if err := send('C', nil); err != nil {
			conn.Close()
			return
		}
		data := <-chunks
		if len(data) == 0 {
			return
		}
		if _, err := input.Write(data); err != nil {
			// A command can close stdin and continue writing output.
			if !errors.Is(err, syscall.EPIPE) {
				conn.Close()
			}
			return
		}
	}
}

func readInput(conn net.Conn, chunks chan<- []byte, credited *atomic.Bool, signalGroup func(syscall.Signal) error) {
	inputClosed := false
	for {
		kind, data, err := forwardproto.Receive(conn, forwardproto.Chunk)
		if err == nil && kind == 'G' {
			sig := forwardproto.SignalNumber(string(data))
			if sig == unix.SIGINT || sig == unix.SIGTERM || sig == unix.SIGHUP {
				if signalGroup(sig) == nil {
					continue
				}
			}
		}
		if err != nil || kind != 'I' || inputClosed || !credited.Swap(false) {
			conn.Close()
			return
		}
		chunks <- data
		inputClosed = len(data) == 0
	}
}

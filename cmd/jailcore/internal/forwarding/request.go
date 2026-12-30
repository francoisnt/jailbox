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

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/service"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"golang.org/x/sys/unix"
)

func request(generation string) error {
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
	kind, payload, err := forwardproto.Receive(conn, forwardproto.RequestLimit)
	if err != nil {
		return refusal(conn, err)
	}
	saved, err := loadManifest()
	if err != nil {
		return refusal(conn, err)
	}
	return dispatch(ctx, conn, kind, payload, saved, generation)
}

func dispatch(ctx context.Context, conn net.Conn, kind byte, payload []byte, saved manifest, generation string) error {
	switch kind {
	case 'P':
		return probeRequest(conn, payload, saved, generation)
	case 'R':
		return relayRequest(ctx, conn, payload, saved)
	default:
		return refusal(conn, errors.New("unsupported Git relay request"))
	}
}

func probeRequest(conn net.Conn, payload []byte, saved manifest, generation string) error {
	if !generationID.Match(payload) {
		return refusal(conn, errors.New("invalid forwarding probe"))
	}
	return forwardproto.Send(conn, 'P', saved.probeResponse(generation, payload))
}

func relayRequest(ctx context.Context, conn net.Conn, payload []byte, saved manifest) error {
	// Relay activation belongs to this forwarding service's launch, not
	// persistent clone/cache state that may survive an off-mode launch.
	if len(saved.RelayGit) == 0 {
		return refusal(conn, errors.New("the Git relay is not active for this sandbox"))
	}
	gitService, selection, ok := bytes.Cut(payload, []byte{0})
	remote, haves, hasHaves := bytes.Cut(selection, []byte{0})
	if !ok || (string(gitService) != "git-upload-pack" && string(gitService) != "git-receive-pack") ||
		len(remote) == 0 || len(remote) > 1024 || bytes.ContainsFunc(remote, func(r rune) bool { return r < 32 || r == 127 }) ||
		hasHaves && (string(remote) != forwardproto.CheckRemote || string(gitService) != "git-receive-pack" || bytes.Contains(haves, []byte{0})) {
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
		Path: self, Args: append([]string{self}, service.Args("git-transfer", relayDir, string(remote), string(gitService))...),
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
		relayLifetime.Close()
		input.Close()
		stdout.Close()
		stderr.Close()
		cmd.Wait()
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
			return cmd.Process.Signal(sig)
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

func readInput(conn net.Conn, chunks chan<- []byte, credited *atomic.Bool, signalTransfer func(syscall.Signal) error) {
	inputClosed := false
	for {
		kind, data, err := forwardproto.Receive(conn, forwardproto.Chunk)
		if err == nil && kind == 'G' {
			sig := forwardproto.SignalNumber(string(data))
			if sig == unix.SIGINT || sig == unix.SIGTERM || sig == unix.SIGHUP {
				if signalTransfer(sig) == nil {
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

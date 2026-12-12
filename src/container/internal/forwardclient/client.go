package forwardclient

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

func Run(operation string, args []string) int {
	status, err := run(operation, args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return status
}

func run(operation string, args []string) (int, error) {
	if operation == "probe" {
		if len(args) != 1 {
			return 1, errors.New("expected a readiness challenge")
		}
		if err := Probe(args[0], os.Stdout); err != nil {
			return 1, err
		}
		return 0, nil
	}
	if len(args) == 0 || args[0] == "" {
		return 1, errors.New("expected a forwarded command")
	}
	cwd, err := syscall.Getwd()
	if err != nil {
		return 1, err
	}
	var relative string
	if cwd != forwardproto.Project {
		var inside bool
		relative, inside = strings.CutPrefix(cwd, forwardproto.Project+"/")
		if !inside {
			return local(args, "outside the sandbox project")
		}
	}
	frame, err := argv.Encode("forwarded command", args)
	if err != nil {
		return 1, err
	}
	if len(relative) > forwardproto.DirectoryLimit {
		return 1, errors.New("forwarded working directory is too long")
	}
	conn, err := net.DialTimeout("unix", forwardproto.Socket, time.Second)
	if err != nil {
		return 1, errors.New(forwardproto.Unavailable)
	}
	status, err := forward(conn, relative, frame)
	var fallback *localFallback
	if errors.As(err, &fallback) {
		return local(args, fallback.reason)
	}
	return status, err
}

const wrapperDir = "/run/jailbox-sshd/host-commands"

// Search the original PATH in order, omitting the forwarding wrapper even
// when its directory has another spelling or a symlink points at it.
func localPath(name, path, cwd string) (string, error) {
	wrapper, _ := os.Stat(filepath.Join(wrapperDir, name))
	for _, dir := range strings.Split(path, string(os.PathListSeparator)) {
		if !filepath.IsAbs(dir) {
			dir = cwd + "/" + dir
		}
		candidate := dir + "/" + name
		info, err := os.Stat(candidate)
		if err != nil || (wrapper != nil && os.SameFile(info, wrapper)) {
			continue
		}
		if file, err := exec.LookPath(candidate); err == nil {
			return file, nil
		}
	}
	return "", fmt.Errorf("local executable %s is unavailable", name)
}

func local(args []string, reason string) (int, error) {
	cwd, err := syscall.Getwd()
	if err == nil {
		var path string
		if search, ok := os.LookupEnv("PATH"); ok {
			path, err = localPath(args[0], search, cwd)
		} else {
			err = fmt.Errorf("local executable %s is unavailable (PATH is unset)", args[0])
		}
		if err == nil {
			err = syscall.Exec(path, args, os.Environ())
		}
	}
	return 125, fmt.Errorf("host command forwarding: %s; %w", reason, err)
}

type localFallback struct{ reason string }

func (f *localFallback) Error() string { return f.reason }

type signalExit struct{ name string }

func (e *signalExit) Error() string { return "host command terminated by " + e.name }

type sender func(byte, []byte) error

func forward(conn net.Conn, relative, frame string) (int, error) {
	request := func(send sender) error {
		if err := send('D', []byte(relative)); err != nil {
			return err
		}
		return send('A', []byte(frame))
	}
	onStart := func() {
		if terminal(os.Stdout) && terminal(os.Stderr) {
			fmt.Fprintln(os.Stderr, "[HOST]")
		}
	}
	return forwardWith(conn, request, onStart, refuseCommand(os.Stderr))
}

// Relay runs a Git transfer for a host remote through the forwarding
// socket. Git runs it from an ext:: remote address with the remote name and
// service. A refusal is answered in Git's protocol, so Git shows it as a
// remote error. A relay request never falls back to running locally.
func Relay(args []string) int {
	if len(args) != 2 || (args[1] != "git-upload-pack" && args[1] != "git-receive-pack") || args[0] == "" {
		fmt.Fprintln(os.Stderr, "Error: expected a host Git remote and a Git service")
		return 2
	}
	refuse := func(message []byte) error {
		line := "ERR jailbox Git relay: " + string(message)
		_, err := fmt.Fprintf(os.Stdout, "%04x%s\n", len(line)+5, line)
		return err
	}
	payload := args[1] + "\x00" + args[0]
	if args[0] == forwardproto.CheckRemote && args[1] == "git-receive-pack" {
		if haves := checkPushHaves(); haves != "" {
			payload += "\x00" + haves
		}
	}
	conn, err := net.DialTimeout("unix", forwardproto.Socket, time.Second)
	if err != nil {
		refuse([]byte(forwardproto.Unavailable))
		return 128
	}
	request := func(send sender) error {
		return send('R', []byte(payload))
	}
	status, err := forwardWith(conn, request, func() {}, refuse)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return status
}

func refuseCommand(stderr io.Writer) func([]byte) error {
	return func(message []byte) error {
		_, err := fmt.Fprintf(stderr, "Error: host command forwarding: %s\n", message)
		return err
	}
}

func forwardWith(conn net.Conn, request func(sender) error, onStart func(), refuse func([]byte) error) (int, error) {
	defer conn.Close()
	var started atomic.Bool
	var lock sync.Mutex
	send := func(kind byte, data []byte) error {
		lock.Lock()
		defer lock.Unlock()
		return forwardproto.Send(conn, kind, data)
	}
	signals := make(chan os.Signal, 16)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	finished := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case sig := <-signals:
				if !started.Load() {
					fmt.Fprintln(os.Stderr, "Error: host command forwarding interrupted. Command outcome is unknown.")
					terminate(sig.(syscall.Signal))
					os.Exit(125)
				}
				if err := send('G', []byte(forwardproto.SignalName(sig.(syscall.Signal)))); err != nil {
					conn.Close()
					return
				}
			case <-finished:
				return
			}
		}
	}()
	status, err := streamFrames(conn, func() error { return request(send) }, os.Stdin, os.Stdout, os.Stderr, send, func() {
		started.Store(true)
		onStart()
	}, refuse)
	signal.Stop(signals)
	close(finished)
	conn.Close() // unblock a signal write before waiting for the goroutine
	<-done
	var exit *signalExit
	if errors.As(err, &exit) {
		sig := forwardproto.SignalNumber(exit.name)
		if sig == 0 {
			return 125, fmt.Errorf("host termination signal %s has no local equivalent", exit.name)
		}
		terminate(sig)
		return 125, fmt.Errorf("could not reproduce host termination by %s", exit.name)
	}
	var fallback *localFallback
	if errors.As(err, &fallback) {
		return status, err
	}
	if err != nil {
		message := "host command forwarding connection interrupted. Command outcome is unknown."
		if !started.Load() {
			message += " Forwarding " + forwardproto.Unavailable
		}
		return 1, errors.New(message)
	}
	return status, nil
}

// Probe writes the response to a generation-bound readiness challenge.
func Probe(challenge string, output io.Writer) error {
	conn, err := net.DialTimeout("unix", forwardproto.Socket, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	if err := forwardproto.Send(conn, 'P', []byte(challenge)); err != nil {
		return err
	}
	kind, response, err := forwardproto.Receive(conn, 64)
	if err != nil || kind != 'P' || len(response) != 64 {
		return errors.New("invalid forwarding readiness response")
	}
	_, err = fmt.Fprintln(output, string(response))
	return err
}

func forwardInput(conn net.Conn, stdin io.Reader, credit <-chan struct{}, send sender) {
	buf := make([]byte, forwardproto.Chunk)
	for range credit {
		n, err := stdin.Read(buf)
		// The host can close its input while output and the exit
		// status are still waiting to be read.
		if n != 0 {
			if err := send('I', buf[:n]); err != nil {
				return
			}
			continue
		}
		if err == io.EOF {
			send('I', nil)
			return
		}
		conn.Close()
		return
	}
}

func streamRequest(conn net.Conn, directory, frame string, stdin io.Reader, stdout, stderr io.Writer, send sender, onStart func()) (int, error) {
	request := func() error {
		if err := send('D', []byte(directory)); err != nil {
			return err
		}
		return send('A', []byte(frame))
	}
	return streamFrames(conn, request, stdin, stdout, stderr, send, onStart, refuseCommand(stderr))
}

func streamFrames(conn net.Conn, request func() error, stdin io.Reader, stdout, stderr io.Writer, send sender, onStart func(), refuse func([]byte) error) (int, error) {
	// A stale listener can accept a connection while its SSH channel is
	// stalled. Bound the wait for admission without timing out running work.
	if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return 1, err
	}
	if err := request(); err != nil {
		if reason, ok := forwardproto.EarlyRefusal(conn); ok {
			return 125, refuse(reason)
		}
		return 1, err
	}
	credit := make(chan struct{}, 1)
	defer close(credit)
	started := false
	for {
		kind, data, err := forwardproto.Receive(conn, forwardproto.Chunk)
		if err != nil {
			return 1, err
		}
		switch {
		case kind == 'S' && len(data) == 0 && !started:
			if err := conn.SetDeadline(time.Time{}); err != nil {
				return 1, err
			}
			started = true
			onStart()
			go forwardInput(conn, stdin, credit, send)
		case kind == 'C' && len(data) == 0 && started:
			select {
			case credit <- struct{}{}:
			default:
				return 1, errors.New("unexpected forwarding credit")
			}
		case kind == 'O' && started:
			if _, err := stdout.Write(data); err != nil {
				return 1, err
			}
		case kind == 'E' && started:
			if _, err := stderr.Write(data); err != nil {
				return 1, err
			}
		case kind == 'X' && started && len(data) == 1:
			return int(data[0]), nil
		case kind == 'X' && started && len(data) > 1:
			return 125, &signalExit{string(data)}
		case kind == 'F' && !started:
			return 125, refuse(data)
		case kind == 'L' && !started:
			return 125, &localFallback{string(data)}
		default:
			return 1, errors.New("invalid forwarding response")
		}
	}
}

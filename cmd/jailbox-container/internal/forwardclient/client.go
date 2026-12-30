package forwardclient

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

type signalExit struct{ name string }

func (e *signalExit) Error() string { return "Git transfer terminated by " + e.name }

var errConnectionLost = errors.New("lost Git relay connection")

type sender func(byte, []byte) error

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
	status, err := forwardWith(conn, payload, refuse)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return status
}

func forwardWith(conn net.Conn, payload string, refuse func([]byte) error) (int, error) {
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
					fmt.Fprintln(os.Stderr, "Error: Git relay interrupted. Transfer outcome is unknown.")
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
	status, err := streamFrames(conn, payload, os.Stdin, os.Stdout, os.Stderr, send, func() {
		started.Store(true)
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
	if err != nil {
		message := "Git relay connection interrupted. Transfer outcome is unknown."
		if errors.Is(err, errConnectionLost) {
			message += " Relay " + forwardproto.Unavailable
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

func streamFrames(conn net.Conn, payload string, stdin io.Reader, stdout, stderr io.Writer, send sender, onStart func(), refuse func([]byte) error) (int, error) {
	// A stale listener can accept a connection while its SSH channel is
	// stalled. Bound the wait for admission without timing out running work.
	if err := conn.SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return 1, errors.Join(errConnectionLost, err)
	}
	if err := send('R', []byte(payload)); err != nil {
		if reason, ok := forwardproto.EarlyRefusal(conn); ok {
			return 125, refuse(reason)
		}
		return 1, errors.Join(errConnectionLost, err)
	}
	credit := make(chan struct{}, 1)
	defer close(credit)
	started := false
	for {
		kind, data, err := forwardproto.Receive(conn, forwardproto.Chunk)
		if err != nil {
			return 1, errors.Join(errConnectionLost, err)
		}
		switch {
		case kind == 'S' && len(data) == 0 && !started:
			if err := conn.SetDeadline(time.Time{}); err != nil {
				return 1, errors.Join(errConnectionLost, err)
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
		default:
			return 1, errors.New("invalid forwarding response")
		}
	}
}

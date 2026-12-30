package forwarding

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

const (
	initialRetry = 250 * time.Millisecond
	maxRetry     = 4 * time.Second
)

func maintainTunnel(ctx context.Context, saved manifest, generation, config, host string, ready chan<- *child, diagnostics io.Writer) error {
	// Launch just validated the container and generated its SSH receipt.
	uptime, err := runTunnel(ctx, saved, config, host, ready, diagnostics)
	var nextLog io.Writer
	for delay := initialRetry; err == nil; delay = min(2*delay, maxRetry) {
		// When a working tunnel is lost, log the first failure to reconnect.
		// Inspection errors postpone that SSH attempt.
		if uptime > 0 {
			nextLog = diagnostics
		}
		if uptime >= maxRetry {
			delay = initialRetry
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		uptime = 0
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		container, inspectErr := podman.InspectContainerID(probe, podman.CLI{}, generation)
		cancel()
		if inspectErr != nil {
			continue
		}
		if container == nil {
			return nil
		}
		state := container.State
		if state == nil || state.Running == nil {
			continue
		}
		if !*state.Running && (state.Status == "stopped" || state.Status == "exited") {
			return nil
		}
		if *state.Running && state.Status == "running" {
			uptime, err = runTunnel(ctx, saved, config, host, ready, nextLog)
			nextLog = nil
		}
	}
	return err
}

// Wait for the authenticated remote helper to start before admitting work.
// A wall-clock deadline also covers a peer that connects but stalls during
// authentication or forwarding setup. It does not limit an established tunnel.
func runTunnel(ctx context.Context, saved manifest, config, host string, ready chan<- *child, diagnostics io.Writer) (time.Duration, error) {
	if ctx.Err() != nil {
		return 0, nil
	}
	var detail tunnelStderr
	var stderr io.Writer
	if diagnostics != nil {
		stderr = &detail
	}
	started, output, err := startTunnel(saved, config, host, stderr)
	if err != nil {
		if diagnostics != nil {
			fmt.Fprintln(diagnostics, "Error:", err)
		}
		return 0, nil
	}
	defer output.Close()
	if tunnelAcknowledged(ctx, output) {
		select {
		case ready <- started:
			connected := time.Now()
			select {
			case <-started.done:
				return time.Since(connected), nil
			case <-ctx.Done():
			}
		case <-started.done:
		case <-ctx.Done():
		}
	}
	err = stopChildren(map[*child]bool{started: true})
	// Keep the service lock until the SSH child is reaped.
	<-started.done
	if diagnostics != nil && ctx.Err() == nil {
		fmt.Fprintln(diagnostics, "Error: SSH forwarding tunnel did not become ready")
		if len(detail) != 0 {
			fmt.Fprintln(diagnostics, strings.TrimRight(string(detail), "\n"))
		}
	}
	return 0, err
}

// Capture a bounded diagnostic even if SSH stays alive after setup and
// continues writing to stderr. Read it only after the child has been reaped.
type tunnelStderr []byte

func (detail *tunnelStderr) Write(p []byte) (int, error) {
	*detail = append(*detail, p[:min(len(p), 4096-len(*detail))]...)
	return len(p), nil
}

func tunnelAcknowledged(ctx context.Context, output *os.File) bool {
	setup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	stopRead := context.AfterFunc(setup, func() { output.Close() })
	defer stopRead()
	var marker [len(forwardproto.TunnelReady)]byte
	_, err := io.ReadFull(output, marker[:])
	return err == nil && setup.Err() == nil && string(marker[:]) == forwardproto.TunnelReady
}

func startTunnel(saved manifest, config, host string, stderr io.Writer) (*child, *os.File, error) {
	command := exec.Command(string(saved.SSH), "-F", config, "-T", "-o", "ExitOnForwardFailure=yes",
		"-o", "ConnectTimeout=3", "-o", "ServerAliveInterval=2", "-o", "ServerAliveCountMax=2",
		"-o", "ControlMaster=no", "-o", "ForwardAgent=no",
		"-R", forwardproto.Socket+":./"+requestSocket, host,
		forwardproto.ContainerHelper+" "+buildversion.Version+" hold")
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	command.Stderr = stderr
	command.WaitDelay = time.Second
	// Keep the remote helper alive until SSH exits, including on retirement.
	hold, err := command.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	output, writer, err := os.Pipe()
	if err != nil {
		hold.Close()
		return nil, nil, err
	}
	defer writer.Close()
	command.Stdout = writer
	started, err := startChild(command)
	if err != nil {
		hold.Close()
		output.Close()
		return nil, nil, err
	}
	return started, output, nil
}

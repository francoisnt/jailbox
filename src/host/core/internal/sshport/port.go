// Package sshport selects and remembers the host SSH port for fresh launches.
package sshport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"strconv"

	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"golang.org/x/sys/unix"
)

const (
	minPort       = 1024
	preferredPort = 32768
	maxPort       = 65535
)

// Parse accepts only the canonical decimal representation of a usable SSH port.
func Parse(text string) (int, error) {
	port, err := strconv.Atoi(text)
	if err != nil || port < minPort || port > maxPort || strconv.Itoa(port) != text {
		return 0, errors.New("expected a decimal SSH port in 1024–65535")
	}
	return port, nil
}

type portRange struct{ first, last int }

func (r portRange) contains(port int) bool { return port >= r.first && port <= r.last }

func checkedRange(first, last int) (portRange, error) {
	// Darwin supports outgoing ranges that count down from first to last.
	low, high := min(first, last), max(first, last)
	if low < 1 || high > maxPort {
		return portRange{}, errors.New("invalid outgoing TCP port range")
	}
	return portRange{low, high}, nil
}

type probe func(int) (bool, error)

func loopbackFree(port int, bind func(int, unix.Sockaddr) error) (bool, error) {
	err := bind(unix.AF_INET, &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}})
	if err == nil {
		err = bind(unix.AF_INET6, &unix.SockaddrInet6{Port: port, Addr: [16]byte{15: 1}})
		if errors.Is(err, unix.EAFNOSUPPORT) || errors.Is(err, unix.EPROTONOSUPPORT) || errors.Is(err, unix.EADDRNOTAVAIL) {
			return true, nil // IPv6 loopback is unavailable.
		}
	}
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, unix.EADDRINUSE):
		return false, nil
	default:
		return false, fmt.Errorf("could not check local SSH port %d: %w", port, err)
	}
}

func bindTCP(family int, address unix.Sockaddr) error {
	fd, err := unix.Socket(family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	// Match Podman's bind so connections in TIME_WAIT do not block reuse.
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		return err
	}
	return unix.Bind(fd, address)
}

func probeLocal(port int) (bool, error) { return loopbackFree(port, bindTCP) }

// Randomize the candidate order so projects launching simultaneously are
// less likely to choose the same port. Both passes use that order.
func choosePort(ctx context.Context, stored int, reserved map[int]bool, outgoing portRange, available probe) (int, error) {
	candidates := rand.Perm(maxPort - minPort + 1)
	for _, prefer := range []bool{true, false} {
		for _, offset := range candidates {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			port := minPort + offset
			preferred := port >= preferredPort && !outgoing.contains(port)
			if preferred != prefer || port == stored || reserved[port] {
				continue
			}
			free, err := available(port)
			if err != nil || free {
				return port, err
			}
		}
	}
	return 0, errors.New("no free local SSH port in 1024–65535")
}

func selectPort(ctx context.Context, engine podman.Engine, projectDir string, diagnostics io.Writer,
	available probe, readRange func() (portRange, error)) (int, error) {
	reserved, err := podman.PublishedPorts(ctx, engine, diagnostics)
	if err != nil {
		return 0, err
	}
	stored, err := readRecords(projectDir, reserved, diagnostics)
	if err != nil {
		return 0, err
	}
	if stored != 0 && !reserved[stored] {
		free, err := available(stored)
		if err != nil || free {
			return stored, err
		}
	}
	outgoing, err := readRange()
	if err != nil {
		return 0, fmt.Errorf("could not read the outgoing TCP port range: %w", err)
	}
	port, err := choosePort(ctx, stored, reserved, outgoing, available)
	if err == nil && stored != 0 {
		fmt.Fprintf(diagnostics, "Note: local SSH port %d is in use; using %d instead.\n", stored, port)
	}
	return port, err
}

func Run(ctx context.Context, operation string, args []string, out, diagnostics io.Writer) error {
	switch operation {
	case "select-ssh-port":
		if len(args) == 1 {
			port, err := selectPort(ctx, podman.CLI{}, args[0], diagnostics, probeLocal, outgoingRange)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, port)
			return err
		}
	case "check-ssh-port":
		if len(args) == 1 {
			port, err := Parse(args[0])
			if err != nil {
				return err
			}
			free, err := probeLocal(port)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, free)
			return err
		}
	case "store-ssh-port":
		if len(args) == 2 {
			port, err := Parse(args[1])
			if err != nil {
				return err
			}
			if err := storeRecord(ctx, args[0], port, diagnostics); err != nil {
				fmt.Fprintf(diagnostics, "Warning: could not store local SSH port %d: %v\n", port, err)
			}
			return nil
		}
	}
	return errors.New("invalid SSH port operation or arguments")
}

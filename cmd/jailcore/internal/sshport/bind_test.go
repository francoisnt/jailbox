package sshport

import (
	"errors"
	"io"
	"net"
	"runtime"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func requireLoopback(t *testing.T, err error) {
	t.Helper()
	switch {
	case err == nil:
	case errors.Is(err, unix.EPERM), errors.Is(err, unix.EACCES),
		errors.Is(err, unix.EAFNOSUPPORT), errors.Is(err, unix.EPROTONOSUPPORT),
		errors.Is(err, unix.EADDRNOTAVAIL):
		t.Skipf("loopback sockets unavailable: %v", err)
	default:
		t.Fatal(err)
	}
}

func testSocket(t *testing.T, family int) int {
	t.Helper()
	fd, err := unix.Socket(family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	requireLoopback(t, err)
	t.Cleanup(func() { unix.Close(fd) })
	return fd
}

func TestBindTCPWithPortHeld(t *testing.T) {
	for _, ip := range []struct {
		name    string
		family  int
		address unix.Sockaddr
	}{
		{"IPv4", unix.AF_INET, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}},
		{"IPv6", unix.AF_INET6, &unix.SockaddrInet6{Addr: [16]byte{15: 1}}},
	} {
		t.Run(ip.name, func(t *testing.T) {
			for _, holder := range []struct {
				name          string
				reuse, listen bool
				busy          bool
			}{
				{"bound without reuse", false, false, true},
				{"bound with reuse", true, false, runtime.GOOS == "darwin"},
				{"listening with reuse", true, true, true},
			} {
				t.Run(holder.name, func(t *testing.T) {
					fd := testSocket(t, ip.family)
					if holder.reuse {
						if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
							t.Fatal(err)
						}
					}
					requireLoopback(t, unix.Bind(fd, ip.address))
					address, err := unix.Getsockname(fd)
					if err != nil {
						t.Fatal(err)
					}
					if holder.listen {
						if err := unix.Listen(fd, 1); err != nil {
							t.Fatal(err)
						}
					}
					var want error
					if holder.busy {
						want = unix.EADDRINUSE
					}
					if err := bindTCP(ip.family, address); !errors.Is(err, want) {
						t.Fatalf("probe = %v, want %v", err, want)
					}
				})
			}
		})
	}
}

func TestBindTCPAfterActiveClose(t *testing.T) {
	// Go's TCP listener uses SO_REUSEADDR, like Podman's forwarder.
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	requireLoopback(t, err)
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	client, err := net.DialTimeout("tcp4", listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	server, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	// The server sends the first FIN and receives the peer's FIN. This puts
	// the server port into TIME_WAIT after the listener closes.
	deadline := time.Now().Add(3 * time.Second)
	for _, conn := range []net.Conn{server, client} {
		if err := conn.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
	}
	if err := server.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, client); err != nil {
		t.Fatal(err)
	}
	if err := client.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, server); err != nil {
		t.Fatal(err)
	}
	for _, conn := range []io.Closer{server, client, listener} {
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}
	address := &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}
	if err := unix.Bind(testSocket(t, unix.AF_INET), address); !errors.Is(err, unix.EADDRINUSE) {
		t.Fatalf("socket fixture did not create a TIME_WAIT conflict: %v", err)
	}
	if err := bindTCP(unix.AF_INET, address); err != nil {
		t.Fatalf("could not reuse a port in TIME_WAIT: %v", err)
	}
}

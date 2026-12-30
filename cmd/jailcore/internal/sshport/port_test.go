package sshport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

type engineFunc func(context.Context, ...string) ([]byte, error)

func (f engineFunc) Output(ctx context.Context, args ...string) ([]byte, error) {
	return f(ctx, args...)
}

func TestSelectPort(t *testing.T) {
	root := stateRoot(t)
	dir := projectState(t, root, "000000000001")
	writeRecord(t, dir, "1024\n", 0600)
	writeRecord(t, projectState(t, root, "000000000002"), "65534\n", 0600)
	writeRecord(t, projectState(t, root, "000000000003"), "65532\n", 0000)
	engine := engineFunc(func(_ context.Context, args ...string) ([]byte, error) {
		if !slices.Equal(args, []string{"ps", "-a", "--format", "json"}) {
			t.Fatalf("unexpected Podman call: %v", args)
		}
		return []byte(`[{"Ports":null},{"State":"exited","Ports":[{"host_port":65532,"range":2}]}]`), nil
	})
	var notices bytes.Buffer
	outgoing := func() (portRange, error) { return portRange{32768, 65531}, nil }
	reuse := func(port int) (bool, error) {
		if port != 1024 {
			t.Fatalf("probed %d before trying stored port", port)
		}
		return true, nil
	}
	port, err := selectPort(t.Context(), engine, dir, &notices, reuse, func() (portRange, error) {
		t.Fatal("stable port should not require an outgoing range")
		return portRange{}, nil
	})
	if err != nil || port != 1024 || !strings.Contains(notices.String(), "ignoring SSH port record") {
		t.Fatalf("reuse = %d, %v, %s", port, err, &notices)
	}

	notices.Reset()
	var tried []int
	port, err = selectPort(t.Context(), engine, dir, &notices, func(port int) (bool, error) {
		tried = append(tried, port)
		return port == 65535, nil
	}, outgoing)
	if err != nil || port != 65535 || !slices.Equal(tried, []int{1024, 65535}) {
		t.Fatalf("replacement = %d, %v, tried %v", port, err, tried)
	}
	if !strings.Contains(notices.String(), "local SSH port 1024 is in use; using 65535 instead") {
		t.Fatalf("missing notice naming both ports: %s", &notices)
	}
	assertRecord(t, dir, "1024\n") // Selection alone never writes.
}

func TestChoosePort(t *testing.T) {
	for _, tc := range []struct {
		name     string
		outgoing portRange
		free     map[int]bool
		want     int
	}{
		{"preferred", portRange{40000, 65000}, map[int]bool{10000: true, 48000: true, 65001: true}, 65001},
		{"all preferred busy", portRange{49152, 65535}, map[int]bool{49152: true}, 49152},
		{"empty preferred range", portRange{32768, 65535}, map[int]bool{1024: true}, 1024},
		{"no port left", portRange{32768, 60999}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tried := make(map[int]bool)
			port, err := choosePort(t.Context(), 0, nil, tc.outgoing, func(port int) (bool, error) {
				if tried[port] || port < 1024 || port > 65535 {
					t.Fatalf("unexpected probe: %d", port)
				}
				tried[port] = true
				return tc.free[port], nil
			})
			if port != tc.want {
				t.Fatalf("selected %d, want %d (err %v)", port, tc.want, err)
			}
			if tc.want == 0 {
				if err == nil || !strings.Contains(err.Error(), "no free local SSH port") || len(tried) != 65535-1024+1 {
					t.Fatalf("exhaustion = %v, tested %d ports", err, len(tried))
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCheckedRange(t *testing.T) {
	for _, ends := range [][2]int{{49152, 65535}, {65535, 49152}} {
		got, err := checkedRange(ends[0], ends[1])
		if want := (portRange{49152, 65535}); err != nil || got != want {
			t.Errorf("range %v = %v, %v, want %v", ends, got, err, want)
		}
	}
}

func TestLoopbackAvailability(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ip4, ip6 error
		free     bool
		failure  error
	}{
		{"free", nil, nil, true, nil},
		{"IPv4 bound without reuse or listening", unix.EADDRINUSE, nil, false, nil},
		{"IPv6 bound", nil, unix.EADDRINUSE, false, nil},
		{"IPv6 unavailable", nil, unix.EADDRNOTAVAIL, true, nil},
		{"IPv6 unsupported", nil, unix.EAFNOSUPPORT, true, nil},
		{"IPv4 unavailable", unix.EADDRNOTAVAIL, nil, false, unix.EADDRNOTAVAIL},
		{"unexpected IPv6 failure", nil, unix.EPERM, false, unix.EPERM},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binds := 0
			free, err := loopbackFree(50222, func(family int, address unix.Sockaddr) error {
				binds++
				switch binds {
				case 1:
					if family != unix.AF_INET || *address.(*unix.SockaddrInet4) != (unix.SockaddrInet4{Port: 50222, Addr: [4]byte{127, 0, 0, 1}}) {
						t.Fatalf("unexpected IPv4 probe: %v", address)
					}
					return tc.ip4
				case 2:
					if family != unix.AF_INET6 || *address.(*unix.SockaddrInet6) != (unix.SockaddrInet6{Port: 50222, Addr: [16]byte{15: 1}}) {
						t.Fatalf("unexpected IPv6 probe: %v", address)
					}
					return tc.ip6
				default:
					t.Fatalf("unexpected probe: %d %v", family, address)
					return nil
				}
			})
			if free != tc.free || !errors.Is(err, tc.failure) || (tc.ip4 == nil && binds != 2) {
				t.Fatalf("probe = %v, %v, %d binds", free, err, binds)
			}
		})
	}
}

func TestSelectionFailsClosed(t *testing.T) {
	root := stateRoot(t)
	dir := projectState(t, root, "000000000001")
	inspectErr := errors.New("engine inspection failed")
	probeErr := errors.New("bind failed")
	for _, tc := range []struct {
		report  string
		failure error
		want    string
	}{
		{"[]", nil, probeErr.Error()},
		{"[]", inspectErr, inspectErr.Error()},
		{"null", nil, "invalid Podman port publication report"},
		{`[{}]`, nil, "missing port mappings"},
		{`[{"Ports":[{"host_port":65535,"range":2}]}]`, nil, "invalid host port mapping"},
	} {
		engine := engineFunc(func(context.Context, ...string) ([]byte, error) {
			return []byte(tc.report), tc.failure
		})
		_, err := selectPort(t.Context(), engine, dir, io.Discard, func(port int) (bool, error) {
			return false, probeErr
		}, func() (portRange, error) { return portRange{}, nil })
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("report %s, failure %v: got %v, want %s", tc.report, tc.failure, err, tc.want)
		}
	}
}

func TestSiblingRecords(t *testing.T) {
	root := stateRoot(t)
	dir := projectState(t, root, "000000000001")
	writeRecord(t, projectState(t, root, "000000000002"), "62000\n", 0600)
	writeRecord(t, projectState(t, root, "000000000003"), "62001\n", 0000)
	var notices bytes.Buffer
	reserved := map[int]bool{62002: true}
	port, err := readRecords(dir, reserved, &notices)
	want := map[int]bool{62000: true, 62002: true}
	if err != nil || port != 0 || !maps.Equal(reserved, want) || !strings.Contains(notices.String(), "000000000003") {
		t.Fatalf("records = %d, %v, %v, %s", port, err, reserved, &notices)
	}
}

package readiness

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/internal/configapi"
)

// /proc/net/route uses little-endian IPv4 addresses on both Linux targets.
func routes(data, gateway string) bool {
	expected := ""
	if gateway != "" {
		ip, err := netip.ParseAddr(gateway)
		if err != nil || !ip.Is4() {
			return false
		}
		b := ip.As4()
		expected = fmt.Sprintf("%02X%02X%02X%02X", b[3], b[2], b[1], b[0])
	}
	header, rows, ok := strings.Cut(data, "\n")
	if !ok || !strings.Contains(header, "Destination") {
		return false
	}
	found := false
	for line := range strings.SplitSeq(rows, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 3 {
			return false
		}
		if f[1] == "00000000" {
			if found || f[2] != expected {
				return false
			}
			found = true
		}
	}
	return found == (expected != "")
}

func isolated(root fs.FS) bool {
	v4, err := fs.ReadFile(root, "proc/net/route")
	if err != nil || !routes(string(v4), "") {
		return false
	}
	v6, err := fs.ReadFile(root, "proc/net/ipv6_route")
	if err != nil {
		return os.IsNotExist(err)
	}
	return isolatedIPv6(string(v6))
}

func isolatedIPv6(data string) bool {
	for line := range strings.SplitSeq(data, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && (len(f) < 10 || f[0] == "00000000000000000000000000000000" && f[1] == "00" && f[9] != "lo") {
			return false
		}
	}
	return true
}

func denialProbe(conn net.Conn, host string) string {
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return "probe-failed"
	}
	if _, err := fmt.Fprintf(conn, "GET http://%s/ HTTP/1.0\r\nHost: %s\r\n\r\n", host, host); err != nil {
		return "probe-failed"
	}
	line, err := bufio.NewReader(conn).ReadSlice('\n')
	if err != nil {
		return "probe-failed"
	}
	if strings.HasPrefix(string(line), "HTTP/1.0 403 ") || strings.HasPrefix(string(line), "HTTP/1.1 403 ") {
		return "denied"
	}
	return "allowlist-failed"
}

// Proxy runs only in the sidecar's network namespace.
func Proxy(gateway, ip, host string, out io.Writer) error {
	return checkProxy(os.DirFS("/"), gateway, out, func() string {
		conn, err := net.DialTimeout("tcp4", net.JoinHostPort(ip, configapi.ProxyPort), 5*time.Second)
		if err != nil {
			return "probe-failed"
		}
		return denialProbe(conn, host)
	})
}

func checkProxy(root fs.FS, gateway string, out io.Writer, probe func() string) error {
	data, err := fs.ReadFile(root, "proc/net/route")
	if err != nil || gateway == "" || !routes(string(data), gateway) {
		_, err = fmt.Fprintln(out, "route-failed")
		return err
	}
	if _, err = fmt.Fprintln(out, "route-ok"); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, probe())
	return err
}

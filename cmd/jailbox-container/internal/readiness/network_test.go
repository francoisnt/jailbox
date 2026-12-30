package readiness

import (
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestProxyEnvironment(t *testing.T) {
	const proxy = "http://10.0.0.2:8888"
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, proxy)
	}
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("no_proxy", os.Getenv("NO_PROXY"))
	if !proxyEnvironment(proxy) {
		t.Fatal("healthy proxy refused")
	}
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"} {
		old := os.Getenv(name)
		t.Setenv(name, "wrong")
		if proxyEnvironment(proxy) {
			t.Fatal(name)
		}
		t.Setenv(name, old)
	}
}

func TestRoutes(t *testing.T) {
	const header = "Iface Destination Gateway\n"
	const route = "eth0 00000000 0100590A\n"
	const local = "eth0 0000590A 00000000\n"
	for _, rows := range []string{route, "", route + route, local, "eth0 00000000 0200590A\n", "eth0 00000000\n"} {
		if routes(header+rows, "10.89.0.1") != (rows == route) || routes(header+rows, "") != (rows == "" || rows == local) {
			t.Fatal(rows)
		}
	}
	const v6 = "00000000000000000000000000000000 00 0 0 0 0 0 0 0 "
	if !isolatedIPv6("") || !isolatedIPv6(v6+"lo") || isolatedIPv6(v6+"eth0") || isolatedIPv6("broken") {
		t.Fatal("IPv6 route isolation")
	}
}

func TestProxyDenial(t *testing.T) {
	for reply, want := range map[string]string{"HTTP/1.0 403 Forbidden\r\n": "denied", "HTTP/1.1 403 Denied\r\n": "denied", "HTTP/1.0 200 OK\r\n": "allowlist-failed", "HTTP/1.0 403": "probe-failed"} {
		client, server := net.Pipe()
		const request = "GET http://blocked.invalid/ HTTP/1.0\r\nHost: blocked.invalid\r\n\r\n"
		received := make(chan string, 1)
		go func() {
			defer server.Close()
			data := make([]byte, len(request))
			n, _ := io.ReadFull(server, data)
			received <- string(data[:n])
			_, _ = io.WriteString(server, reply)
		}()
		if got := denialProbe(client, "blocked.invalid"); got != want || <-received != request {
			t.Fatal(reply, got)
		}
	}
}

func TestProxyRouteBeforeProbe(t *testing.T) {
	const gateway = "10.89.0.1"
	const header = "Iface Destination Gateway\n"
	const valid = header + "eth0 00000000 0100590A\n"
	for _, data := range []string{"", header, header + "eth0 00000000 0200590A\n", valid} {
		root := fstest.MapFS{}
		if data != "" {
			root["proc/net/route"] = &fstest.MapFile{Data: []byte(data)}
		}
		var out strings.Builder
		err := checkProxy(root, gateway, &out, func() string {
			if data != valid || out.String() != "route-ok\n" {
				t.Fatal("probed before verifying the gateway", data)
			}
			return "denied"
		})
		want := "route-failed\n"
		if data == valid {
			want = "route-ok\ndenied\n"
		}
		if err != nil || out.String() != want {
			t.Fatal(data, out.String(), err)
		}
	}
}

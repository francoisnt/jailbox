package readiness

import (
	"os"
	"os/user"
	"strings"
	"testing"
	"testing/fstest"
)

func TestSessionIdentity(t *testing.T) {
	account := &user.User{Uid: "1500", Gid: "1500"}
	if !identity(account, 1500, 1500) || identity(nil, 1500, 1500) || identity(&user.User{Uid: "0", Gid: "0"}, 0, 0) || identity(account, 1501, 1500) || identity(account, 1500, 1501) || identity(&user.User{Uid: "1500", Gid: "1501"}, 1500, 1500) {
		t.Fatal("managed uid/gid mismatch")
	}
}

func TestHardening(t *testing.T) {
	const status = "CapEff:\t0000000000000000\nCapBnd:\t0000000000000000\nNoNewPrivs:\t1\n"
	if !hardened(status) {
		t.Fatal("healthy process rejected")
	}
	for _, field := range strings.Split(strings.TrimSpace(status), "\n") {
		for _, bad := range []string{"", field + "0"} {
			if hardened(strings.Replace(status, field, bad, 1)) {
				t.Fatal(field, bad)
			}
		}
	}
}

func TestSessionArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"/project"}, {"/project", "", "extra"}} {
		if _, ok := parseSession(args); ok {
			t.Fatal(args)
		}
	}
}

func TestSessionFiles(t *testing.T) {
	dir := t.TempDir()
	root := os.DirFS(dir)
	auth := dir + "/run/jailbox-sshd/authorized_keys"
	if err := os.MkdirAll(dir+"/run/jailbox-sshd", 0700); err != nil {
		t.Fatal(err)
	}
	s := session{project: dir + "/missing"}
	if got := s.checkFiles(root); got != "authorized-keys" {
		t.Fatal(got)
	}
	if err := os.WriteFile(auth, []byte("public key"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := s.checkFiles(root); got != "project-write" {
		t.Fatal(got)
	}
	s.project = dir
	if got := s.checkFiles(root); got != "" {
		t.Fatal(got)
	}
}

func TestSessionCheck(t *testing.T) {
	lane := t.TempDir()
	const proxy = "http://10.0.0.2:8888"
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, proxy)
	}
	t.Setenv("NO_PROXY", "localhost,127.0.0.1")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")
	t.Setenv("no_proxy", "localhost,127.0.0.1")
	const rootMount = "1 0 0:1 / / ro - ext4 root rw\n"
	laneMount := "2 1 0:2 / " + strings.ReplaceAll(lane, " ", `\040`) + " rw - tmpfs tmpfs rw\n"
	const portalMount = "3 1 0:3 / /portal rw - ext4 portal rw\n"
	const header = "Iface Destination Gateway\n"
	const keys = "run/jailbox-sshd/authorized_keys"
	const table = "proc/self/mountinfo"
	const status = "proc/1/status"
	const ipv4 = "proc/net/route"
	const ipv6 = "proc/net/ipv6_route"
	for _, tc := range []struct{ scenario, want string }{
		{"healthy", "ok"},
		{"wrong user", "identity"},
		{"missing keys", "authorized-keys"},
		{"missing project", "project-write"},
		{"var/run/docker.sock", "sockets"},
		{"run/podman/podman.sock", "sockets"},
		{"missing mount table", "root-mount"},
		{"writable root", "root-mount"},
		{"duplicate root", "root-mount"},
		{"missing portal", "portal-mount"},
		{"missing status", "hardening"},
		{"privileged", "hardening"},
		{"wrong proxy", "proxy-env"},
		{"missing routes", "direct-route"},
		{"IPv4 default", "direct-route"},
		{"IPv6 default", "direct-route"},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			root := fstest.MapFS{
				keys:   {},
				table:  {Data: []byte(rootMount + laneMount + portalMount)},
				status: {Data: []byte("CapEff: 0000000000000000\nCapBnd: 0000000000000000\nNoNewPrivs: 1\n")},
				ipv4:   {Data: []byte(header)},
				ipv6:   {},
			}
			c := credentials{&user.User{Uid: "1000", Gid: "1000"}, 1000, 1000}
			s := session{project: lane, proxy: proxy}
			switch tc.scenario {
			case "wrong user":
				c.uid++
			case "missing keys":
				delete(root, keys)
			case "missing project":
				s.project += "/missing"
			case "var/run/docker.sock", "run/podman/podman.sock":
				root[tc.scenario] = &fstest.MapFile{Mode: os.ModeSocket}
			case "missing portal":
				root[table].Data = []byte(rootMount + laneMount)
			case "missing mount table":
				delete(root, table)
			case "writable root":
				root[table].Data = []byte(strings.Replace(rootMount, " ro ", " rw ", 1) + laneMount)
			case "duplicate root":
				root[table].Data = []byte(rootMount + rootMount)
			case "missing status":
				delete(root, status)
			case "privileged":
				root[status].Data = []byte(strings.Replace(string(root[status].Data), "Privs: 1", "Privs: 0", 1))
			case "wrong proxy":
				t.Setenv("HTTPS_PROXY", "wrong")
			case "missing routes":
				delete(root, ipv4)
			case "IPv4 default":
				root[ipv4].Data = []byte(header + "eth0 00000000 0100590A\n")
			case "IPv6 default":
				root[ipv6].Data = []byte("00000000000000000000000000000000 00 0 0 0 0 0 0 0 eth0\n")
			}
			if got := s.check(root, func() credentials { return c }); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

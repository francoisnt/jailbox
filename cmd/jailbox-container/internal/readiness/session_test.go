package readiness

import (
	"errors"
	"os"
	"os/user"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/mounts"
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

func TestSessionMounts(t *testing.T) {
	dir := t.TempDir()
	lane, file, setup := dir+"/lane", dir+"/file", dir+"/setup"
	if err := os.Mkdir(lane, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"full", dir, "", "false", "2", "0", "2", lane, file, "/", dir, setup}
	s, ok := parseSession(args)
	if !ok || s.writable || s.project != dir {
		t.Fatal(s)
	}
	const root = "1 0 0:1 / / ro - ext4 root rw\n"
	record := func(path, mode string) string {
		return "2 1 0:1 / " + strings.ReplaceAll(path, " ", `\040`) + " " + mode + " - tmpfs tmpfs rw\n"
	}
	data := root + record(dir, "ro") + record(lane, "rw") + record(file, "rw")
	check := func(data, want string) {
		t.Helper()
		table, err := mounts.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.checkMounts(table); got != want {
			t.Fatal(got, want)
		}
	}
	before, err := os.Stat(lane)
	if err != nil {
		t.Fatal(err)
	}
	check(data, "")
	check(strings.Replace(data, " rw -", " ro -", 1), "lane-mount")
	check(data+root, "mount:0")
	check(strings.Replace(data, "/ ro -", "/ rw -", 1), "mount:0")
	check(strings.Replace(data, record(dir, "ro"), "", 1), "mount:1")
	s.mode = "launch"
	check(data, "mount:2")
	s.mode = "full"
	if err := os.WriteFile(setup, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check(data, "mount:2")
	check(data+record(setup, "ro"), "")
	if err := os.Remove(setup); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", setup); err != nil {
		t.Fatal(err)
	}
	check(data, "mount:2")
	if info, err := os.Stat(lane); err != nil || info.ModTime() != before.ModTime() {
		t.Fatal("attachment changed directory")
	}
	if text, err := os.ReadFile(file); err != nil || string(text) != "original" {
		t.Fatal("attachment changed file")
	}
	for _, bad := range []string{"-1", "3", "9999999999999999999999999999999"} {
		args[5] = bad
		if _, ok := parseSession(args); ok {
			t.Fatal("invalid hidden count", bad)
		}
	}
}

func TestMasks(t *testing.T) {
	dir := t.TempDir()
	if !masked(dir, "directory") || masked(dir, "file") || masked(dir+"/missing", "directory") {
		t.Fatal("incorrect directory observation")
	}
	if err := os.WriteFile(dir+"/exposed", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if masked(dir, "directory") || masked(dir+"/exposed", "file") || masked("/dev/zero", "file") {
		t.Fatal("exposed mask")
	}
	if runtime.GOOS == "linux" && !masked("/dev/null", "file") {
		t.Fatal("null mask refused")
	}
}

func TestMarkers(t *testing.T) {
	dir := t.TempDir()
	existing := dir + "/.jailbox-write.preexisting"
	if err := os.WriteFile(existing, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := probeDirectories([]string{existing}, func(string) error { t.Fatal("probed file"); return nil }); got != "ok" {
		t.Fatal(got)
	}
	if got := probeDirectories([]string{dir + "/missing"}, os.Remove); got != "lane-write" {
		t.Fatal(got)
	}
	for _, fault := range []string{"", "failure", "signal"} {
		called := false
		got := probeDirectories([]string{dir}, func(path string) error {
			called = true
			if path == existing {
				t.Fatal("removed existing marker")
			}
			switch fault {
			case "signal":
				if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				time.Sleep(50 * time.Millisecond)
			case "failure":
				return errors.New("remove failed")
			}
			return os.Remove(path)
		})
		if !called || got != map[string]string{"": "ok", "failure": "probe-cleanup", "signal": "lane-write"}[fault] {
			t.Fatal(fault, got)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
			t.Fatal(files, err)
		}
		if data, err := os.ReadFile(existing); err != nil || string(data) != "original" {
			t.Fatal("preexisting file changed")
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
	s := session{project: dir + "/missing", writable: true}
	if got := s.checkFiles(root); got != "authorized-keys" {
		t.Fatal(got)
	}
	if err := os.WriteFile(auth, []byte("public key"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := s.checkFiles(root); got != "project-write" {
		t.Fatal(got)
	}
	s.writable = false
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
		{"missing mount table", "mount:0"},
		{"writable root", "mount:0"},
		{"missing lane", "lane-mount"},
		{"hidden directory", "ok"},
		{"exposed contents", "hidden-mask"},
		{"missing mask mount", "hidden-mask"},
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
				table:  {Data: []byte(rootMount + laneMount)},
				status: {Data: []byte("CapEff: 0000000000000000\nCapBnd: 0000000000000000\nNoNewPrivs: 1\n")},
				ipv4:   {Data: []byte(header)},
				ipv6:   {},
			}
			c := credentials{&user.User{Uid: "1000", Gid: "1000"}, 1000, 1000}
			s := session{project: lane, writable: true, proxy: proxy, write: []string{lane}, readOnly: []string{"/"}, required: 1}
			switch tc.scenario {
			case "wrong user":
				c.uid++
			case "missing keys":
				delete(root, keys)
			case "missing project":
				s.project += "/missing"
			case "var/run/docker.sock", "run/podman/podman.sock":
				root[tc.scenario] = &fstest.MapFile{Mode: os.ModeSocket}
			case "missing mount table":
				delete(root, table)
			case "writable root":
				root[table].Data = []byte(strings.Replace(rootMount, " ro ", " rw ", 1) + laneMount)
			case "missing lane":
				root[table].Data = []byte(rootMount)
			case "hidden directory", "exposed contents", "missing mask mount":
				dir := t.TempDir()
				s.hidden = []string{"directory", dir}
				if tc.scenario != "missing mask mount" {
					record := "3 1 0:3 / " + strings.ReplaceAll(dir, " ", `\040`) + " ro - tmpfs tmpfs rw\n"
					root[table].Data = append(root[table].Data, record...)
				}
				if tc.scenario == "exposed contents" {
					if err := os.WriteFile(dir+"/secret", nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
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
			for _, mode := range []string{"full", "mounts", "launch"} {
				s.mode = mode
				want := tc.want
				if mode == "mounts" && want != "mount:0" && want != "lane-mount" && want != "hidden-mask" {
					want = "ok"
				}
				markers := 0
				got := s.check(root, func() credentials { return c }, func(path string) error {
					markers++
					return os.Remove(path)
				})
				if got != want {
					t.Fatalf("%s returned %q, want %q", mode, got, want)
				}
				wantMarkers := 0
				if mode == "launch" && want == "ok" {
					wantMarkers = 1
				}
				if markers != wantMarkers {
					t.Fatalf("%s created %d markers, want %d", mode, markers, wantMarkers)
				}
			}
		})
	}
}

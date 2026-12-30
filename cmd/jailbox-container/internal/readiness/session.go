package readiness

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/mounts"
	"golang.org/x/sys/unix"
)

func identity(account *user.User, uid, gid int) bool {
	return account != nil && uid > 0 && uid == gid && account.Uid == strconv.Itoa(uid) && account.Gid == account.Uid
}

func hardened(status string) bool {
	required := map[string]string{"CapEff:": "0000000000000000", "CapBnd:": "0000000000000000", "NoNewPrivs:": "1"}
	for line := range strings.SplitSeq(status, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if want, ok := required[fields[0]]; ok {
			if len(fields) != 2 || fields[1] != want {
				return false
			}
			delete(required, fields[0])
		}
	}
	return len(required) == 0
}

func proxyEnvironment(url string) bool {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		if os.Getenv(name) != url {
			return false
		}
	}
	for _, key := range []string{"ALL_PROXY", "all_proxy"} {
		if v, ok := os.LookupEnv(key); !ok || v != "" {
			return false
		}
	}
	return os.Getenv("NO_PROXY") == "localhost,127.0.0.1" && os.Getenv("no_proxy") == "localhost,127.0.0.1"
}

func masked(path, kind string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	if kind == "file" {
		if info.Mode()&os.ModeCharDevice == 0 {
			return false
		}
		device := uint64(info.Sys().(*syscall.Stat_t).Rdev)
		return unix.Major(device) == 1 && unix.Minor(device) == 3
	}
	if kind != "directory" || !info.IsDir() {
		return false
	}
	dir, err := os.Open(path)
	if err != nil {
		return false
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	return err == io.EOF
}

type session struct {
	mode, project, proxy    string
	writable                bool
	write, hidden, readOnly []string
	required                int
}

func parseSession(args []string) (session, bool) {
	var s session
	if len(args) < 8 {
		return s, false
	}
	s.mode, s.project, s.proxy, s.writable = args[0], args[1], args[2], args[3] == "true"
	if s.mode != "mounts" && s.mode != "full" && s.mode != "launch" || !s.writable && args[3] != "false" {
		return s, false
	}
	paths := args[7:]
	for i, dst := range []*[]string{&s.write, &s.hidden} {
		n, err := strconv.Atoi(args[4+i])
		if err != nil || n < 0 || n > len(paths) {
			return s, false
		}
		*dst, paths = paths[:n], paths[n:]
	}
	s.readOnly = paths
	count, err := strconv.Atoi(args[6])
	s.required = count
	return s, err == nil && count > 0 && count <= len(paths) && paths[0] == "/" && len(s.hidden)%2 == 0
}

func (s session) checkMounts(table mounts.Table) string {
	for i := 0; i < len(s.hidden); i += 2 {
		kind, path := s.hidden[i], s.hidden[i+1]
		if !table.Mask(path, kind) || !masked(path, kind) {
			return "hidden-mask"
		}
	}
	for _, path := range s.write {
		if !table.Mode(path, "rw") {
			return "lane-mount"
		}
		if unix.Access(path, unix.W_OK) != nil {
			return "lane-write"
		}
	}
	for i, path := range s.readOnly {
		if table.Mode(path, "ro") {
			continue
		}
		if s.mode == "full" && i >= s.required {
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				continue
			}
		}
		return "mount:" + strconv.Itoa(i)
	}
	return ""
}

// Catch termination until the marker we created is gone. A failed removal
// gets one cleanup retry but still fails the launch.
func probeDirectories(paths []string, remove func(string) error) string {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil || ctx.Err() != nil {
			return "lane-write"
		}
		if !info.IsDir() {
			continue
		}
		f, err := os.CreateTemp(path, ".jailbox-write.*")
		if err != nil {
			return "lane-write"
		}
		closeErr := f.Close()
		if err := remove(f.Name()); err != nil {
			_ = os.Remove(f.Name())
			return "probe-cleanup"
		}
		if closeErr != nil || ctx.Err() != nil {
			return "lane-write"
		}
	}
	return "ok"
}

func (s session) checkFiles(root fs.FS) string {
	if info, err := fs.Stat(root, "run/jailbox-sshd/authorized_keys"); err != nil || !info.Mode().IsRegular() {
		return "authorized-keys"
	}
	if s.writable && unix.Access(s.project, unix.W_OK) != nil {
		return "project-write"
	}
	for _, socket := range []string{"var/run/docker.sock", "run/podman/podman.sock"} {
		if info, err := fs.Stat(root, socket); err == nil && info.Mode()&os.ModeSocket != 0 {
			return "sockets"
		}
	}
	return ""
}

type credentials struct {
	account  *user.User
	uid, gid int
}

func currentCredentials() credentials {
	account, err := user.Lookup("jailbox")
	if err != nil {
		return credentials{}
	}
	return credentials{account, os.Geteuid(), os.Getegid()}
}

func (s session) check(root fs.FS, current func() credentials, remove func(string) error) string {
	if s.mode != "mounts" {
		c := current()
		if !identity(c.account, c.uid, c.gid) {
			return "identity"
		}
		if failure := s.checkFiles(root); failure != "" {
			return failure
		}
	}
	table, err := mounts.Read(root)
	if err != nil {
		return "mount:0"
	}
	if failure := s.checkMounts(table); failure != "" {
		return failure
	}
	if s.mode == "mounts" {
		return "ok"
	}
	status, err := fs.ReadFile(root, "proc/1/status")
	if err != nil || !hardened(string(status)) {
		return "hardening"
	}
	if s.proxy != "" {
		if !proxyEnvironment(s.proxy) {
			return "proxy-env"
		}
		if !isolated(root) {
			return "direct-route"
		}
	}
	if s.mode == "launch" && len(s.write) > 0 {
		return probeDirectories(s.write, remove)
	}
	return "ok"
}

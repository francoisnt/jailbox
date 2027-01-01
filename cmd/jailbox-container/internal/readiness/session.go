package readiness

import (
	"io/fs"
	"os"
	"os/user"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/mounts"
	"github.com/francoisnt/jailbox/internal/sandbox"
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

type session struct{ project, proxy string }

func parseSession(args []string) (session, bool) {
	if len(args) != 2 {
		return session{}, false
	}
	return session{args[0], args[1]}, true
}

func (s session) checkFiles(root fs.FS) string {
	if info, err := fs.Stat(root, "run/jailbox-sshd/authorized_keys"); err != nil || !info.Mode().IsRegular() {
		return "authorized-keys"
	}
	if unix.Access(s.project, unix.W_OK) != nil {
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

func (s session) check(root fs.FS, current func() credentials) string {
	c := current()
	if !identity(c.account, c.uid, c.gid) {
		return "identity"
	}
	if failure := s.checkFiles(root); failure != "" {
		return failure
	}
	table, err := mounts.Read(root)
	if err != nil || !table.Mode("/", "ro") {
		return "root-mount"
	}
	if !table.Mode(sandbox.Portal, "rw") {
		return "portal-mount"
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
	return "ok"
}

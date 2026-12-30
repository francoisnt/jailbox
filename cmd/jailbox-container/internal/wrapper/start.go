package wrapper

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/mounts"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/projectpermissions"
	"github.com/francoisnt/jailbox/internal/configapi"
	"golang.org/x/sys/unix"
)

func checkPath(path, kind string) error {
	info, err := os.Lstat(path)
	switch {
	case err == nil && info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("symlink: %s", path)
	case kind == "directory":
		if err != nil || !info.IsDir() {
			return fmt.Errorf("missing directory: %s", path)
		}
	default:
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("missing regular file: %s", path)
		}
	}
	uid := info.Sys().(*syscall.Stat_t).Uid
	if uid != 0 && int(uid) != os.Geteuid() {
		return fmt.Errorf("incompatible owner: %s", path)
	}
	if info.Mode()&0022 != 0 {
		return fmt.Errorf("writable by group or others: %s", path)
	}
	if kind == "private" {
		if info.Mode()&0077 != 0 {
			return fmt.Errorf("exposed private key: %s", path)
		}
		if unix.Access(path, unix.R_OK) != nil {
			return fmt.Errorf("unreadable private key: %s", path)
		}
	}
	return nil
}

func keys(dir string) error {
	key := dir + "/ssh_host_ed25519_key"
	authorized := dir + "/authorized_keys"
	if err := checkPath(authorized, "file"); err != nil {
		return err
	}
	if err := checkPath(key, "private"); err != nil {
		return err
	}
	if err := checkPath(key+".pub", "file"); err != nil {
		return err
	}
	derived, err := exec.Command("ssh-keygen", "-y", "-P", "", "-f", key).Output()
	if err != nil {
		return errors.New("invalid server key")
	}
	published, err := os.ReadFile(key + ".pub")
	line, _, _ := strings.Cut(string(published), "\n")
	a, b := strings.Fields(string(derived)), strings.Fields(line)
	if err != nil || len(a) < 2 || len(b) < 2 || a[0] != b[0] || a[1] != b[1] {
		return errors.New("mismatched server pair")
	}
	if exec.Command("ssh-keygen", "-l", "-f", authorized).Run() != nil {
		return errors.New("invalid authorized keys")
	}
	return nil
}

func validate() error {
	const auth = "/run/jailbox-sshd"
	const policy = "/run/jailbox"
	for _, dir := range []string{"/", "/run", auth, policy} {
		if err := checkPath(dir, "directory"); err != nil {
			return err
		}
	}
	if err := checkPath(policy+"/path-policy.txt", "file"); err != nil {
		return err
	}
	table, err := mounts.Read(os.DirFS("/"))
	if err != nil {
		return fmt.Errorf("cannot inspect the mount table for %s: %w", auth, err)
	}
	for _, dir := range []string{auth, policy} {
		if err := table.Immutable(dir); err != nil {
			return err
		}
	}
	if err := keys(auth); err != nil {
		return err
	}
	f, err := os.CreateTemp("/run", ".jailbox-entrypoint-probe.*")
	if err != nil {
		return errors.New("daemon state directory is not writable")
	}
	return errors.Join(f.Close(), os.Remove(f.Name()))
}

func sessionEnvironment() (string, error) {
	proxy, ok := os.LookupEnv("JAILBOX_SSH_PROXY_URL")
	if !ok {
		return "", errors.New("missing jailbox SSH proxy configuration")
	}
	if proxy == "" {
		return "SetEnv JAILBOX_FILTERED=no", nil
	}
	if !strings.HasPrefix(proxy, "http://") || !strings.HasSuffix(proxy, ":"+configapi.ProxyPort) {
		return "", errors.New("invalid jailbox SSH proxy URL")
	}
	address := strings.TrimSuffix(strings.TrimPrefix(proxy, "http://"), ":"+configapi.ProxyPort)
	octets := strings.Split(address, ".")
	if len(octets) != 4 || strings.Trim(address, "0123456789.") != "" {
		return "", errors.New("invalid jailbox SSH proxy IPv4 address")
	}
	for _, octet := range octets {
		if len(octet) == 0 || len(octet) > 3 || len(octet) == 3 && octet > "255" {
			return "", errors.New("invalid jailbox SSH proxy IPv4 octet")
		}
	}
	const bypass = "localhost,127.0.0.1"
	return fmt.Sprintf("SetEnv JAILBOX_FILTERED=yes ALL_PROXY= all_proxy= HTTP_PROXY=%s HTTPS_PROXY=%s http_proxy=%s https_proxy=%s NO_PROXY=%s no_proxy=%s", proxy, proxy, proxy, proxy, bypass, bypass), nil
}

func daemon(sshd, env string, replace func(string, []string, []string) error) error {
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"} {
		if err := os.Unsetenv(name); err != nil {
			return err
		}
	}
	args := []string{"-f", config, "-o", env}
	if err := run(sshd, append([]string{"-t"}, args...)...); err != nil {
		return err
	}
	return replace(sshd, append([]string{sshd, "-D", "-e"}, args...), os.Environ())
}

func Start() error {
	env, err := sessionEnvironment()
	if err != nil {
		return err
	}
	sshd, err := exec.LookPath("sshd")
	if err != nil {
		return errors.New("sshd not found")
	}
	if err := validate(); err != nil {
		return fmt.Errorf("sshd runtime directory/authentication validation failed: %w", err)
	}
	if err := projectpermissions.Run(os.Stderr, true); err != nil {
		fmt.Fprintln(os.Stderr, "Warning: could not reconcile sandbox project file permissions:", err)
	}
	return daemon(sshd, env, syscall.Exec)
}

// Package wrapper prepares the development image as root and starts its
// unprivileged SSH server at runtime.
package wrapper

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/sandbox"
)

func available(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Remote SSH needs bash, a downloader, tar and the server runtime libraries.
// Alpine also needs the native modules used by VSCodium REH.
func packages() error {
	switch {
	case available("apt-get"):
		if err := run("apt-get", "update"); err != nil {
			return err
		}
		if err := run("apt-get", "install", "-y", "openssh-server", "bash", "curl", "git", "procps", "ca-certificates", "tar", "libc6", "libstdc++6"); err != nil {
			return err
		}
		if err := run("apt-get", "clean"); err != nil {
			return err
		}
		entries, err := filepath.Glob("/var/lib/apt/lists/*")
		if err != nil {
			return err
		}
		for _, name := range entries {
			if !strings.HasPrefix(filepath.Base(name), ".") {
				if err := os.RemoveAll(name); err != nil {
					return err
				}
			}
		}
		return nil
	case available("apk"):
		return run("apk", "add", "--no-cache", "openssh", "bash", "curl", "git", "procps", "ca-certificates", "tar", "shadow", "musl", "libgcc", "libstdc++", "flock", "gcompat", "krb5-libs", "webkit2gtk-4.1")
	case available("dnf"), available("yum"):
		manager, proc := "dnf", "procps-ng"
		if !available(manager) {
			manager, proc = "yum", "procps"
		}
		if err := run(manager, "install", "-y", "openssh-server", "bash", "curl", "git", proc, "ca-certificates", "tar", "glibc", "libgcc", "libstdc++"); err != nil {
			return err
		}
		return run(manager, "clean", "all")
	default:
		return errors.New("no supported package manager (apt-get, apk, dnf, yum)")
	}
}

func selectID(preferred, passwd, group string) (string, error) {
	used := map[int]bool{}
	for i, data := range []string{passwd, group} {
		for line := range strings.SplitSeq(data, "\n") {
			fields := strings.Split(line, ":")
			if len(fields) < 3 {
				continue
			}
			if fields[0] == "jailbox" {
				if i == 0 {
					return "", fmt.Errorf("managed user 'jailbox' already exists in the dev image with UID %s.\nFix: remove or rename that user in the dev image. jailbox always creates its own managed user.", fields[2])
				}
				return "", errors.New("managed group 'jailbox' already exists in the dev image.")
			}
			if n, err := strconv.Atoi(fields[2]); err == nil {
				used[n] = true
			}
		}
	}
	if n, err := strconv.Atoi(preferred); err == nil && n > 0 && n <= sandbox.MaxManagedID && strconv.Itoa(n) == preferred && !used[n] {
		return preferred, nil
	}
	for n := 1000; n <= sandbox.MaxManagedID; n++ {
		if !used[n] {
			return strconv.Itoa(n), nil
		}
	}
	return "", fmt.Errorf("no available managed user/group ID in range 1000-%d.", sandbox.MaxManagedID)
}

const home = "/home/jailbox"

func createUser(preferred string) error {
	passwd, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return err
	}
	group, err := os.ReadFile("/etc/group")
	if err != nil {
		return err
	}
	id, err := selectID(preferred, string(passwd), string(group))
	if err != nil {
		return err
	}

	const shell = "/usr/local/lib/jailbox/jailbox-shell"
	switch {
	case available("useradd") && available("groupadd"):
		if err := run("groupadd", "-g", id, "jailbox"); err != nil {
			return err
		}
		err = run("useradd", "-m", "-d", home, "-u", id, "-g", "jailbox", "-s", shell, "jailbox")
	case available("adduser") && available("addgroup"):
		if err := run("addgroup", "-g", id, "jailbox"); err != nil {
			return err
		}
		err = run("adduser", "-D", "-u", id, "-G", "jailbox", "-h", home, "-s", shell, "jailbox")
	default:
		return errors.New("cannot create jailbox (no supported user/group tools)")
	}
	if err != nil {
		return err
	}
	passwd, err = os.ReadFile("/etc/passwd")
	if err != nil {
		return err
	}
	return configureUser(string(passwd), id)
}

func configureUser(passwd, id string) error {
	for line := range strings.SplitSeq(passwd, "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 || f[0] != "jailbox" || f[2] != id || f[3] != id {
			continue
		}
		if f[5] != home {
			return errors.New("invalid managed home: expected /home/jailbox")
		}
		if !available(f[6]) {
			return fmt.Errorf("managed user 'jailbox' has unusable shell '%s'. Check execute permissions under /usr/local/lib/jailbox.", f[6])
		}
		if err := os.MkdirAll(f[5], 0755); err != nil {
			return err
		}
		n, _ := strconv.Atoi(id)
		if err := os.Chown(f[5], n, n); err != nil {
			return err
		}
		if err := os.Chmod(f[5], 0755); err != nil {
			return err
		}
		// '*' disables passwords without locking out non-PAM key authentication.
		if available("usermod") {
			return run("usermod", "-p", "*", "jailbox")
		}
		return nil
	}
	return errors.New("could not verify the managed jailbox account")
}

// Replace individual files without following links or changing unrelated
// image files (including hard links to an old destination).
func installFile(path string, data []byte, mode os.FileMode) error {
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("unsafe runtime destination: %s", path)
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	return errors.Join(err, f.Close())
}

func installTree(source, target string, mode os.FileMode) error {
	// The image may redirect its shared lib directory. Never
	// follow links below that root when installing jailbox files.
	return installDirectory(source, target, mode, os.Stat)
}

func installDirectory(source, target string, mode os.FileMode, stat func(string) (os.FileInfo, error)) error {
	entries, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	if info, err := stat(target); os.IsNotExist(err) {
		if err := os.Mkdir(target, 0755); err != nil {
			return err
		}
		if err := os.Chmod(target, 0755); err != nil {
			return err
		}
	} else if err != nil || !info.IsDir() {
		return fmt.Errorf("unsafe runtime directory: %s", target)
	}
	for _, entry := range entries {
		src, dst := filepath.Join(source, entry.Name()), filepath.Join(target, entry.Name())
		switch {
		case entry.IsDir():
			if err := installDirectory(src, dst, mode, os.Lstat); err != nil {
				return err
			}
			if err := os.Chmod(dst, 0755); err != nil {
				return err
			}
		case entry.Type().IsRegular():
			data, err := os.ReadFile(src)
			if err != nil {
				return err
			}
			if err := installFile(dst, data, mode); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported runtime source: %s", src)
		}
	}
	return nil
}

func featureCheck(diagnostics io.Writer) error {
	cmd := exec.Command("sshd", "-T", "-f", "/dev/null", "-o", "SetEnv JAILBOX_SSH_FEATURE_CHECK=yes")
	cmd.Stderr = diagnostics
	if cmd.Run() != nil {
		return errors.New("could not validate SSH server session settings; jailbox requires SetEnv support (OpenSSH 7.8+). Check the error above and update the development image if unsupported.")
	}
	return nil
}

func checkPortal(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("remove the file or symbolic link at /portal in the development image. Jailbox needs this path for a shared folder")
	}
	return nil
}

func Setup(preferred string) error {
	if os.Geteuid() != 0 {
		return errors.New("wrapper setup requires root")
	}
	// Reject conflicts before installing packages. Check again at the
	// end because image setup can create new paths.
	if err := checkPortal(sandbox.Portal); err != nil {
		return err
	}
	if err := packages(); err != nil {
		return fmt.Errorf("could not install wrapper packages. Check the development image repositories and package manager: %w", err)
	}
	if !available("sshd") {
		return errors.New("sshd not found after package installation")
	}
	// The root-run feature test needs baseline keys and a privilege separation
	// directory. Runtime uses fresh host keys on a separate read-only mount.
	if err := run("ssh-keygen", "-A"); err != nil {
		return err
	}
	if err := os.MkdirAll("/run/sshd", 0755); err != nil {
		return err
	}
	if err := os.Chmod("/run/sshd", 0755); err != nil {
		return err
	}
	if err := featureCheck(os.Stderr); err != nil {
		return err
	}
	if err := installFile(config, []byte(serverConfig), 0644); err != nil {
		return err
	}
	if err := installTree("/tmp/jailbox-container/lib", "/usr/local/lib", 0644); err != nil {
		return err
	}
	if err := os.Chmod("/usr/local/lib/jailbox/jailbox-container", 0755); err != nil {
		return err
	}
	if !available("/bin/bash") {
		return errors.New("install Bash at /bin/bash in the development image")
	}
	if err := os.Symlink("jailbox-container", "/usr/local/lib/jailbox/jailbox-shell"); err != nil {
		return err
	}
	if err := createUser(preferred); err != nil {
		return err
	}
	if err := os.MkdirAll("/etc/profile.d", 0755); err != nil {
		return err
	}
	if err := installFile("/etc/profile.d/zz-jailbox-path.sh", []byte(`if [ -n "${JAILBOX_IMAGE_PATH-}" ] && { [ -z "${BASH_VERSION-}" ] || shopt -q login_shell; }; then
    export PATH="$JAILBOX_IMAGE_PATH"
fi
`), 0644); err != nil {
		return err
	}
	git, err := exec.LookPath("git")
	if err != nil || !filepath.IsAbs(git) {
		return errors.New("cannot locate the image Git executable")
	}
	if err := installFile("/usr/local/lib/jailbox/image-git-path", []byte(git+"\n"), 0644); err != nil {
		return err
	}
	return checkPortal(sandbox.Portal)
}

const config = "/etc/ssh/jailbox_sshd_config"

// The relay requires Unix remote forwards. PermitListen none still denies
// remote TCP listeners. Set both spellings of keyboard-interactive auth.
const serverConfig = "Port " + sandbox.SSHPort + `
PidFile /run/sshd.pid
HostKey /run/jailbox-sshd/ssh_host_ed25519_key
StrictModes yes
PermitRootLogin no
PasswordAuthentication no
PubkeyAuthentication yes
AuthorizedKeysFile /run/jailbox-sshd/authorized_keys
ChallengeResponseAuthentication no
KbdInteractiveAuthentication no
PermitEmptyPasswords no
UsePAM no
AllowTcpForwarding yes
PermitListen none
AllowAgentForwarding no
X11Forwarding no
AllowStreamLocalForwarding yes
StreamLocalBindUnlink yes
PermitTunnel no
GatewayPorts no
AllowUsers jailbox
`

package wrapper

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestSessionEnvironment(t *testing.T) {
	const key = "JAILBOX_SSH_PROXY_URL"
	t.Setenv(key, "")
	if got, err := sessionEnvironment(); err != nil || got != "SetEnv JAILBOX_FILTERED=no" {
		t.Fatal(got, err)
	}
	t.Setenv(key, "http://10.240.32.2:8888")
	if got, err := sessionEnvironment(); err != nil || got != "SetEnv JAILBOX_FILTERED=yes ALL_PROXY= all_proxy= HTTP_PROXY=http://10.240.32.2:8888 HTTPS_PROXY=http://10.240.32.2:8888 http_proxy=http://10.240.32.2:8888 https_proxy=http://10.240.32.2:8888 NO_PROXY=localhost,127.0.0.1 no_proxy=localhost,127.0.0.1" {
		t.Fatal(got, err)
	}
	for _, bad := range []string{"http://10.0.0.1:8888 OTHER=value", "http://10.0.0.1:8888\nAllowUsers *", "http://$(touch marker):8888", "http://10.*.0.1:8888", "http://10.0.0.1.:8888", "http://10..0.1:8888", "http://256.0.0.1:8888", "http://10.0.1:8888", "http://10.0.0.1:80", "https://10.0.0.1:8888"} {
		t.Setenv(key, bad)
		if got, err := sessionEnvironment(); err == nil || got != "" {
			t.Fatal(bad, got)
		}
	}
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	if _, err := sessionEnvironment(); err == nil {
		t.Fatal("accepted missing proxy setting")
	}
}

func TestDaemon(t *testing.T) {
	if strings.Contains(serverConfig, "AcceptEnv") {
		t.Fatal("SSH must not import client settings")
	}
	for _, line := range []string{"Port 2222", "AllowAgentForwarding no", "X11Forwarding no", "PermitListen none", "PermitRootLogin no", "PasswordAuthentication no", "StrictModes yes", "AllowUsers jailbox"} {
		if !slices.Contains(strings.Split(serverConfig, "\n"), line) {
			t.Fatal(line)
		}
	}
	dir := t.TempDir()
	data, err := os.ReadFile("../../../../tests/fixtures/ssh-session/sshd.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := dir + "/sshd"
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("SESSION_TRACE", dir+"/trace")
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"} {
		t.Setenv(name, "stale")
	}
	t.Setenv("JAILBOX_SSH_PROXY_URL", "malformed")
	replace := func(name string, args, env []string) error {
		if name != path || args[0] != path {
			t.Fatal(name, args)
		}
		cmd := exec.Command(name, args[1:]...)
		cmd.Env = env
		return cmd.Run()
	}
	if err := Start(); err == nil || !strings.Contains(err.Error(), "invalid jailbox SSH proxy") {
		t.Fatal("bad proxy accepted")
	}
	if _, err := os.Stat(dir + "/trace"); !os.IsNotExist(err) {
		t.Fatal("unexpected daemon call")
	}
	t.Setenv("JAILBOX_SSH_PROXY_URL", "")
	const options = "-f\n/etc/ssh/jailbox_sshd_config\n-o\nSetEnv JAILBOX_FILTERED=no\n"
	for _, status := range []string{"0", "42"} {
		t.Setenv("SESSION_CHECK_STATUS", status)
		t.Setenv("SESSION_START_STATUS", "43")
		if err := os.WriteFile(dir+"/trace", nil, 0600); err != nil {
			t.Fatal(err)
		}
		env, err := sessionEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		err = daemon(path, env, replace)
		want := "-t\n" + options
		code := 42
		if status == "0" {
			want += "-D\n-e\n" + options
			code = 43
		}
		var exit *exec.ExitError
		got, readErr := os.ReadFile(dir + "/trace")
		if !errors.As(err, &exit) || exit.ExitCode() != code || readErr != nil || string(got) != want {
			t.Fatal(err, readErr, string(got))
		}
		var diagnostics strings.Builder
		err = featureCheck(&diagnostics)
		if diagnostics.String() != "feature probe diagnostic\n" {
			t.Fatal("lost server diagnostic", diagnostics.String())
		}
		if (err == nil) != (status == "0") || err != nil && !strings.Contains(err.Error(), "SetEnv support (OpenSSH 7.8+)") {
			t.Fatal(err)
		}
	}
}

func TestKeys(t *testing.T) {
	dir := t.TempDir()
	key := dir + "/ssh_host_ed25519_key"
	if err := exec.Command("ssh-keygen", "-t", "ed25519", "-f", key, "-N", "", "-q").Run(); err != nil {
		t.Fatal(err)
	}
	public, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	auth := dir + "/authorized_keys"
	if err := os.WriteFile(auth, public, 0600); err != nil {
		t.Fatal(err)
	}
	for path, mode := range map[string]os.FileMode{auth: 0600, key: 0600, key + ".pub": 0644} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := keys(dir); err != nil {
		t.Fatal(err)
	}
	refuse := func(reason string) {
		t.Helper()
		if err := keys(dir); err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatal(reason, err)
		}
	}
	if err := os.Chmod(key, 0644); err != nil {
		t.Fatal(err)
	}
	refuse("exposed private key")
	if err := os.Chmod(key, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(auth, 0660); err != nil {
		t.Fatal(err)
	}
	refuse("writable by group")
	if err := os.Chmod(auth, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range [][2]string{{auth, "invalid authorized keys"}, {key + ".pub", "mismatched server pair"}, {key, "invalid server key"}} {
		if err := os.WriteFile(tc[0], []byte("invalid\n"), 0600); err != nil {
			t.Fatal(err)
		}
		refuse(tc[1])
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(auth, key); err != nil {
		t.Fatal(err)
	}
	refuse("symlink")
}

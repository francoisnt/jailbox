package resources

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	batch "github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/sshport"
	"github.com/francoisnt/jailbox/internal/readiness"
)

type Credentials struct{ Dir, Host, Port, User, Proxy string }

func (s Credentials) root() string { return s.Dir + "/ssh-generation" }
func quote(path string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path) + `"`
}

func (o operations) Instructions(ctx context.Context, target batch.Target) error {
	path, host := target.Config, target.Host
	if err := ctx.Err(); err != nil {
		return err
	}
	w := o.out
	exists := "no"
	if _, err := os.Lstat(path); err == nil {
		exists = "yes"
	} else if !os.IsNotExist(err) {
		exists = "unknown (could not inspect path)"
	}
	include := "This path cannot be represented safely in an SSH Include instruction."
	if filepath.IsAbs(path) && !control.MatchString(path) && !strings.ContainsAny(path, "*?[]%$") {
		include = "Manual ~/.ssh/config instruction:\n  Include " + quote(path)
	}
	_, err := fmt.Fprintf(w, "SSH config path: %s\nHost alias: %s\nConfig path exists: %s\nPath existence does not establish safe attachment; use connection-info for validated metadata.\n%s\n", path, host, exists, include)
	return err
}

func (s Credentials) config() (string, error) {
	if _, err := sshport.Parse(s.Port); err != nil {
		return "", err
	}
	if control.MatchString(s.Host+s.User) || s.Host == "" || s.User == "" {
		return "", invalid
	}
	block := fmt.Sprintf(`Host %s
    HostName localhost
    Port %s
    User %s
    IdentityFile %s
    IdentitiesOnly yes
    PreferredAuthentications publickey
    PasswordAuthentication no
    StrictHostKeyChecking yes
    UserKnownHostsFile %s
    GlobalKnownHostsFile /dev/null
    UpdateHostKeys no
    BatchMode yes
    ForwardAgent no
    ForwardX11 no
`, s.Host, s.Port, s.User, quote(s.root()+"/key"), quote(s.root()+"/known_hosts"))
	if s.Proxy != "" && !validURL(s.Proxy) {
		return "", errors.New("could not determine an internal proxy IPv4 URL")
	}
	return block, nil
}

const serverKey = "/server/ssh_host_ed25519_key"

func (o operations) CreateSSH(ctx context.Context, s Credentials) (result error) {
	if err := RequireNoSSH(ctx, s.Dir); err != nil {
		return err
	}
	if err := runtimeDir(s.Dir, true); err != nil {
		return err
	}
	block, err := s.config()
	if err != nil {
		return err
	}
	var stage string
	defer func() {
		if stage != "" {
			cleanup := fault.Do("ssh-staging-cleanup", func() error { return os.RemoveAll(stage) })
			if cleanup != nil {
				result = errors.Join(result, fmt.Errorf("SSH preparation cleanup failed. Run 'jailbox stop'. It keeps persistent homes and deletes ephemeral homes: %w", cleanup))
			}
		}
	}()
	if err := fault.Do("ssh-allocation", func() error {
		var err error
		stage, err = os.MkdirTemp(s.Dir, ".ssh-generation.")
		return err
	}); err != nil {
		return err
	}
	if err := fault.Do("ssh-server-directory", func() error { return os.Mkdir(stage+"/server", 0700) }); err != nil {
		return err
	}
	for _, pair := range []struct{ role, path string }{{"client", "/key"}, {"server", serverKey}} {
		if err := fault.Do("ssh-"+pair.role+"-key", func() error {
			err := o.command(ctx, nil, o.diagnostic, "ssh-keygen", "-t", "ed25519", "-f", stage+pair.path, "-N", "", "-C", "jailbox-"+pair.role, "-q")
			return err
		}); err != nil {
			return fmt.Errorf("could not generate SSH %s key: %w", pair.role, err)
		}
	}
	client, err := os.ReadFile(stage + "/key.pub")
	if err != nil {
		return err
	}
	public, err := os.ReadFile(stage + serverKey + ".pub")
	if err != nil {
		return err
	}
	if err := fault.Do("ssh-authorization", func() error { return os.WriteFile(stage+"/server/authorized_keys", client, 0600) }); err != nil {
		return err
	}
	if err := fault.Do("ssh-private-permissions", func() error {
		for _, file := range []string{"/key", serverKey, "/server/authorized_keys"} {
			if err := os.Chmod(stage+file, 0600); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if err := fault.Do("ssh-public-permissions", func() error {
		if err := os.Chmod(stage+"/key.pub", 0644); err != nil {
			return err
		}
		return os.Chmod(stage+serverKey+".pub", 0644)
	}); err != nil {
		return err
	}
	if err := os.WriteFile(stage+"/known_hosts", []byte("[localhost]:"+s.Port+" "+string(public)), 0600); err != nil {
		return err
	}
	if err := os.WriteFile(stage+"/ssh_config", []byte(block), 0600); err != nil {
		return err
	}
	if err := o.validate(ctx, s, stage); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fault.Do("ssh-publication", func() error { return os.Rename(stage, s.root()) })
}

func (o operations) pair(ctx context.Context, key string) (string, bool) {
	public, err := os.ReadFile(key + ".pub")
	if err != nil || bytes.IndexByte(public, 0) >= 0 || bytes.Count(public, []byte("\n")) != 1 || !bytes.HasSuffix(public, []byte("\n")) {
		return "", false
	}
	derived := readiness.Buffer{Limit: readiness.OutputLimit}
	err = o.command(ctx, &derived, nil, "ssh-keygen", "-y", "-P", "", "-f", key)
	displayed, actual := bytes.Fields(public), bytes.Fields(derived.Bytes())
	return string(public), err == nil && !derived.Extra && len(displayed) >= 2 && len(actual) >= 2 && bytes.Equal(displayed[0], actual[0]) && bytes.Equal(displayed[1], actual[1])
}

func matches(path, want string) bool {
	got, err := os.ReadFile(path)
	return err == nil && string(got) == want
}

func (o operations) validate(ctx context.Context, s Credentials, root string) error {
	if err := statePath(s.Dir); err != nil {
		return err
	}
	for _, dir := range []string{s.Dir, root, root + "/server"} {
		if !safeFile(dir, 0700, true) {
			return errors.New("SSH generation has unsafe directory metadata.")
		}
	}
	for _, name := range []string{"/key", "/key.pub", "/known_hosts", "/ssh_config", "/server/authorized_keys", serverKey, serverKey + ".pub"} {
		mode := os.FileMode(0600)
		if strings.HasSuffix(name, ".pub") {
			mode = 0644
		}
		if !safeFile(root+name, mode, false) {
			return fmt.Errorf("SSH generation has invalid %s metadata.", name[1:])
		}
	}
	config, err := s.config()
	if err != nil {
		return err
	}
	client, ok := o.pair(ctx, root+"/key")
	public, valid := o.pair(ctx, root+serverKey)
	if !ok || !valid || !matches(root+"/server/authorized_keys", client) || !matches(root+"/known_hosts", "[localhost]:"+s.Port+" "+public) || !matches(root+"/ssh_config", config) {
		return errors.New("SSH generation has inconsistent keys, pin, or SSH configuration.")
	}
	return nil
}

var containerID = regexp.MustCompile("^[a-f0-9]{64}$")

func Receipt(ctx context.Context, root string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return receipt(root)
}

func receipt(root string) (string, error) {
	if err := statePath(root); err != nil {
		return "", err
	}
	file := root + "/container-id"
	// Podman owns the exact receipt mode. Other users must not be able to write it.
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&022 != 0 || !safeFile(file, info.Mode().Perm(), false) {
		return "", errors.New("SSH generation has invalid container identity metadata.")
	}
	data, err := os.ReadFile(file)
	id := strings.TrimSuffix(string(data), "\n")
	if err != nil || !containerID.MatchString(id) {
		return "", errors.New("SSH generation has invalid container identity.")
	}
	return id, nil
}

func (o operations) Resume(ctx context.Context, state compatibility.Snapshot, s Credentials) error {
	if err := o.validate(ctx, s, s.root()); err != nil {
		return err
	}
	id, err := receipt(s.root())
	if err != nil {
		return err
	}
	// Check the live instance after reading its receipt. A concurrent replacement
	// can reuse the name, config path and port but cannot reuse this ID.
	c, err := podman.Decode[podman.Container](podman.Inspect(ctx, o.engine, o.diagnostic, "container", s.Host)[s.Host])
	if err != nil || c == nil || !containerID.MatchString(c.ID) {
		return errors.New("SSH generation container identity inspection failed.")
	}
	if c.ID != id {
		return errors.New("SSH generation belongs to a different container.")
	}
	return state.CheckSSH(compatibility.SSH{Name: s.Host, ID: id, Generation: s.root(), Proxy: s.Proxy})
}

func (o operations) WaitSSH(ctx context.Context, target batch.Target) error {
	config, host := target.Config, target.Host
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := fault.SSHReady(); err != nil {
		return err
	}
	fmt.Fprintln(o.out, "⏳ Waiting for sshd...")
	// Four short pauses followed by the original thirty one-second waits.
	delay := 100 * time.Millisecond
	for i := 1; i <= 34; i++ {
		if err := o.command(ctx, nil, nil, "ssh", "-F", config, "-o", "ConnectTimeout=1", host, "true"); err == nil {
			_, err = fmt.Fprintf(o.out, "✅ SSH is up (attempt %d)\n", i)
			return err
		}
		if err := o.pause(ctx, delay); err != nil {
			return err
		}
		delay = min(2*delay, time.Second)
	}
	fmt.Fprintf(o.diagnostic, "Error: sshd did not become ready in time. Check container logs:\n  podman logs %s\n", host)
	if err := o.command(ctx, o.diagnostic, o.diagnostic, "podman", "logs", host); err != nil {
		fmt.Fprintf(o.diagnostic, "Could not read container logs: %v\n", err)
	}
	return errors.New("SSH readiness timed out")
}

func (o operations) Downloader(ctx context.Context, release, host, url string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	command := []string{"disable"}
	if url != "" {
		if !validURL(url) {
			return invalid
		}
		command = []string{"enable", url}
	}
	return fault.Do("proxy-session-configuration", func() error {
		return o.management(ctx, release, host, append([]string{"downloader"}, command...)...)
	})
}

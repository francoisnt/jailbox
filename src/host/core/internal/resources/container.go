package resources

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/sshport"
)

// Config receives the parent-first overlays from the resolved mount policy.
// Operation flags and the image are deliberately outside its argument list.
type Config struct {
	Name, Generation, Label, UID, Network, Proxy, Volume, User, Port string
	Source, Remote, Memory, CPU, PIDs                                string
	Writable                                                         bool
	Overlays, Hidden                                                 []string
}

func (c Config) mounts() ([]string, string, error) {
	var mounts []string
	for _, record := range c.Overlays {
		mode, path, ok := strings.Cut(record, "\t")
		if !ok || (mode != "ro" && mode != "rw") || path == "" {
			return nil, "", invalid
		}
		mounts = append(mounts, "-v", c.Source+"/"+path+":"+c.Remote+"/"+path+":Z,"+mode+",rprivate")
	}
	return mounts, c.Mask(), nil
}

func (c Config) Mask() string {
	var hidden []string
	for _, path := range c.Hidden {
		hidden = append(hidden, c.Remote+"/"+path)
	}
	if len(hidden) > 0 {
		return "mask=" + strings.Join(hidden, ":")
	}
	return ""
}

func (c Config) Arguments() ([]string, error) {
	if c.Name == "" || c.Volume == "" || c.Network == "" || c.Source == "" || c.Remote == "" || c.Generation == "" || c.User == "" || !containerID.MatchString(strings.TrimPrefix(c.Label, "jailbox.config-digest=")) || !strings.HasPrefix(c.Label, "jailbox.config-digest=") {
		return nil, errors.New("incomplete container launch state")
	}
	if _, err := sshport.Parse(c.Port); err != nil {
		return nil, err
	}
	if !managedID(c.UID) {
		return nil, errors.New("managed image identity is not initialized")
	}
	if c.Proxy != "" && !validURL(c.Proxy) {
		return nil, invalid
	}
	opts := "Z,rprivate"
	if !c.Writable {
		opts = "Z,ro,rprivate"
	}
	args := []string{
		"--name", c.Name, "--cidfile", c.Generation + "/container-id", "--http-proxy=false",
		"--env", "JAILBOX_SSH_PROXY_URL=" + c.Proxy, "--label", c.Label,
		"--userns=keep-id:uid=" + c.UID + ",gid=" + c.UID, "--user", c.UID + ":" + c.UID,
		"--network", c.Network, "--read-only",
		// Tools may unpack executables into /tmp. Only /run needs private ownership.
		"--tmpfs", "/tmp:rw,size=512m", "--mount", "type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true",
		"-v", c.Generation + "/server:/run/jailbox-sshd:ro,Z", "-v", c.Generation + "/path-policy:/run/jailbox:ro,Z",
		"-v", c.Volume + ":/home/" + c.User, "-p", "127.0.0.1:" + c.Port + ":2222",
		"-v", c.Source + ":" + c.Remote + ":" + opts,
	}
	mounts, mask, err := c.mounts()
	if err != nil {
		return nil, err
	}
	args = append(args, mounts...)
	if mask != "" {
		args = append(args, "--security-opt", mask)
	}
	return append(args, "--memory="+c.Memory, "--cpus="+c.CPU, "--pids-limit="+c.PIDs, "--cap-drop=ALL", "--security-opt=no-new-privileges"), nil
}

func mountInputs(a []string) (Config, error) {
	if len(a) < 3 {
		return Config{}, invalid
	}
	n, err := strconv.Atoi(a[2])
	if err != nil || n < 0 || n > len(a)-3 {
		return Config{}, invalid
	}
	return Config{Source: a[0], Remote: a[1], Overlays: a[3 : 3+n], Hidden: a[3+n:]}, nil
}

// The runtime gate also uses just the resolved mounts on its passive probes.
func writeMounts(w io.Writer, a []string) error {
	c, err := mountInputs(a)
	if err != nil {
		return err
	}
	mounts, mask, err := c.mounts()
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, strings.Join(append([]string{"mask\t" + mask}, mounts...), "\n"))
	return err
}
func (o operations) launch(ctx context.Context, a []string) error {
	c, err := mountInputs(a[14:])
	if err != nil {
		return err
	}
	c.Name, c.Generation, c.Label, c.UID, c.Network, c.Proxy, c.Volume, c.User, c.Port = a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7], a[8]
	c.Memory, c.CPU, c.PIDs = a[9], a[10], a[11]
	if a[12] != "true" && a[12] != "false" || a[13] == "" {
		return invalid
	}
	c.Writable = a[12] == "true"
	return o.Launch(ctx, c, a[13])
}
func (o operations) Launch(ctx context.Context, c Config, image string) error {
	args, err := c.Arguments()
	if err != nil {
		return err
	}
	info, err := os.Stat(c.Generation + "/server/authorized_keys")
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("container launch requires initialized SSH credentials")
	}
	return o.mutate(ctx, "development-container", append(append([]string{"run", "-d"}, args...), image)...)
}

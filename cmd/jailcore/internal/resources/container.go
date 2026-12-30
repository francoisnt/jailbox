package resources

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/sshport"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"github.com/francoisnt/jailbox/internal/sandbox"
)

// Limits holds the development container's Podman resource limits.
type Limits struct {
	Memory, CPU, PIDs string
}

// Config receives the parent-first overlays from the resolved mount policy.
// Operation flags and the image are deliberately outside its argument list.
type Config struct {
	Name, Generation, Label string
	UID, User, Volume       string
	Network, Proxy, Port    string
	Source, Remote          string
	Limits                  Limits
	Writable                bool
	Overlays                []pathpolicy.Rule
	Hidden                  []string
}

func (c Config) mounts() ([]string, string, error) {
	var mounts []string
	for _, rule := range c.Overlays {
		path := rule.Path
		if path == "" {
			return nil, "", invalid
		}
		var mode string
		switch rule.Class {
		case pathpolicy.ReadOnly:
			mode = "ro"
		case pathpolicy.Writable:
			mode = "rw"
		default:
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

// Ignore application defaults on both development probes and SSH containers.
func developmentOptions() []string {
	return []string{"--workdir=/", "--image-volume=ignore", "--no-healthcheck", "--stop-signal=SIGTERM"}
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
	}
	args = append(args, developmentOptions()...)
	args = append(args,
		// Tools may unpack executables into /tmp. Only /run needs private ownership.
		"--tmpfs", "/tmp:rw,size=512m", "--mount", "type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true",
		"-v", c.Generation+"/server:/run/jailbox-sshd:ro,Z", "-v", c.Generation+"/path-policy:/run/jailbox:ro,Z",
		"-v", c.Volume+":/home/"+c.User, "-p", "127.0.0.1:"+c.Port+":"+sandbox.SSHPort,
		"-v", c.Source+":"+c.Remote+":"+opts,
	)
	mounts, mask, err := c.mounts()
	if err != nil {
		return nil, err
	}
	args = append(args, mounts...)
	if mask != "" {
		args = append(args, "--security-opt", mask)
	}
	return append(args, "--memory="+c.Limits.Memory, "--cpus="+c.Limits.CPU, "--pids-limit="+c.Limits.PIDs, "--cap-drop=ALL", "--security-opt=no-new-privileges"), nil
}

func (o operations) Launch(ctx context.Context, c Config, image string) error {
	if image == "" {
		return invalid
	}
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

package resources

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/sshport"
	"github.com/francoisnt/jailbox/internal/sandbox"
)

// Limits holds the development container's Podman resource limits.
type Limits struct {
	Memory, CPU, PIDs string
}

// Operation flags and the image are deliberately outside its argument list.
type Config struct {
	Name, Generation, Label             string
	UID, User, Volume                   string
	Network, Proxy, Port                string
	Source, Remote, Portal, PortalToken string
	Limits                              Limits
}

// Ignore application defaults on both development probes and SSH containers.
func developmentOptions() []string {
	return []string{"--workdir=/", "--image-volume=ignore", "--no-healthcheck", "--stop-signal=SIGTERM"}
}

func (c Config) Arguments() ([]string, error) {
	if c.Name == "" || c.Volume == "" || c.Network == "" || c.Portal == "" || c.PortalToken == "" || c.Source == "" || c.Remote == "" || c.Generation == "" || c.User == "" || !containerID.MatchString(strings.TrimPrefix(c.Label, "jailbox.config-digest=")) || !strings.HasPrefix(c.Label, "jailbox.config-digest=") {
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
	args := []string{
		"--name", c.Name, "--cidfile", c.Generation + "/container-id", "--http-proxy=false",
		"--env", "JAILBOX_SSH_PROXY_URL=" + c.Proxy, "--label", c.Label, "--label", sandbox.PortalLabel + "=" + c.PortalToken,
		"--userns=keep-id:uid=" + c.UID + ",gid=" + c.UID, "--user", c.UID + ":" + c.UID,
		"--network", c.Network, "--read-only",
	}
	args = append(args, developmentOptions()...)
	args = append(args,
		// Tools may unpack executables into /tmp. Only /run needs private ownership.
		"--tmpfs", "/tmp:rw", "--mount", "type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true",
		"-v", c.Generation+"/server:/run/jailbox-sshd:ro,Z", "-v", c.Generation+"/path-policy:/run/jailbox:ro,Z",
		"-v", c.Volume+":/home/"+c.User, "-p", "127.0.0.1:"+c.Port+":"+sandbox.SSHPort,
		"-v", c.Source+":"+c.Remote+":Z,rprivate",
		"-v", c.Portal+":"+sandbox.Portal+":Z,rprivate",
	)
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

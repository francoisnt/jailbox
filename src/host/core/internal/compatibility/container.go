package compatibility

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/host/core/internal/sshport"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

var gateway = regexp.MustCompile(`^([0-9]{1,3}\.){3}[0-9]{1,3}$`)
var identity = regexp.MustCompile(`^([1-9][0-9]{0,4}):([1-9][0-9]{0,4})$`)
var mappingEntry = regexp.MustCompile(`^[0-9]+:[0-9]+:[0-9]+$`)

func is[T comparable](v *T, want T) bool { return v != nil && *v == want }

func oneOf(v *string, options ...string) bool {
	return v != nil && slices.Contains(options, *v)
}

func empty[T any](f podman.Field[T], size int) bool { return f.Set && size == 0 }

func containerProperty(name, property string, valid bool) error {
	if valid {
		return nil
	}
	return refused("%s on '%s' is incompatible", property, name)
}

func hardening(c *podman.Container) error {
	h := c.HostConfig
	if h == nil {
		return fmt.Errorf("could not inspect container properties on '%s'", c.Name)
	}
	if err := containerProperty(c.Name, "runtime hardening",
		is(h.ReadonlyRootfs, true) && is(h.Privileged, false) &&
			empty(c.EffectiveCaps, len(c.EffectiveCaps.Value)) && empty(c.BoundingCaps, len(c.BoundingCaps.Value)) &&
			empty(h.CapAdd, len(h.CapAdd.Value)) && empty(h.Devices, len(h.Devices.Value))); err != nil {
		return err
	}
	noPrivileges := 0
	for _, option := range h.SecurityOpt {
		if option == "no-new-privileges" || option == "no-new-privileges=true" {
			noPrivileges++
		}
	}
	if err := containerProperty(c.Name, "no-new-privileges", noPrivileges == 1); err != nil {
		return err
	}
	if err := containerProperty(c.Name, "namespace isolation",
		oneOf(h.PidMode, "", "private") && oneOf(h.IpcMode, "", "private", "shareable") &&
			oneOf(h.UTSMode, "", "private") && h.NetworkMode != nil && *h.NetworkMode != "host" && is(c.Pod, "")); err != nil {
		return err
	}
	_, tmp := h.Tmpfs["/tmp"]
	_, run := h.Tmpfs["/run"]
	return containerProperty(c.Name, "tmpfs mount inventory", len(h.Tmpfs) == 2 && tmp && run)
}

func attachments(c *podman.Container, state snapshot, networks []string, proxyIP string) error {
	if c.Created.IsZero() || c.Created.UnixNano() <= 0 {
		return fmt.Errorf("invalid creation time for '%s'", c.Name)
	}
	ids := make([]string, 0, len(networks))
	for _, name := range networks {
		n, err := podman.Decode[podman.Network](state.Networks[name])
		if err != nil || n == nil || n.Created.IsZero() {
			return fmt.Errorf("could not inspect network identity and creation time '%s'", name)
		}
		if !digest.MatchString(n.ID) {
			return fmt.Errorf("invalid network identity for '%s'", name)
		}
		ids = append(ids, n.ID)
		if n.Created.After(c.Created) {
			return refused("network '%s' was recreated beneath '%s'", name, c.Name)
		}
	}
	if c.NetworkSettings == nil || c.State == nil || c.State.Running == nil ||
		*c.State.Running != (c.State.Status == "running") {
		return fmt.Errorf("could not inspect container properties on '%s'", c.Name)
	}
	endpoints := c.NetworkSettings.Networks
	if err := containerProperty(c.Name, "network attachment count", len(endpoints) == len(networks)); err != nil {
		return err
	}
	for index, name := range networks {
		endpoint := endpoints[name]
		if err := containerProperty(c.Name, "network '"+name+"' attachment presence", endpoint != nil); err != nil {
			return err
		}
		// Podman 4.9 can report the name. Creation ordering above still
		// prevents a replacement from passing by reusing that name.
		id := endpoint.NetworkID
		if err := containerProperty(c.Name, "network '"+name+"' attachment identity", id == "" || id == name || id == ids[index]); err != nil {
			return err
		}
		if err := containerProperty(c.Name, "network '"+name+"' stopped attachment", id != "" || !*c.State.Running); err != nil {
			return err
		}
	}
	return containerProperty(c.Name, "proxy address", len(networks) != 2 || !*c.State.Running || endpoints[networks[0]].IPAddress == proxyIP)
}

// Compare raw mount paths here. A path containing shell record separators
// cannot change the meaning of the comparison or become shell input.
func checkMount(c *podman.Container, dst, kind, source string, rw bool, propagation string) error {
	count := 0
	for _, m := range c.Mounts {
		if m.Destination != dst {
			continue
		}
		count++
		sourceOK := m.Name == source
		if kind == "bind" {
			sourceOK = is(m.Source, source)
		}
		if m.Type != kind || !sourceOK || !is(m.RW, rw) || (propagation != "" && !is(m.Propagation, propagation)) {
			return containerProperty(c.Name, "mount '"+dst+"'", false)
		}
	}
	return containerProperty(c.Name, "mount '"+dst+"'", count == 1)
}

// Trim the final component without collapsing a preceding link/.. pair.
func parent(path string) string {
	path = strings.TrimRight(path, "/")
	index := strings.LastIndexByte(path, '/')
	if index <= 0 {
		return "/"
	}
	if prefix := strings.TrimRight(path[:index], "/"); prefix != "" {
		return prefix
	}
	return "/"
}

func authMounts(c *podman.Container, generation, runtime, url string) string {
	if c.Mounts == nil {
		return "mount inspection failed"
	}
	if checkMount(c, "/run/jailbox-sshd", "bind", runtime, false, "") != nil {
		return "has unsafe authentication mounts"
	}
	for _, m := range c.Mounts {
		if m.Source == nil {
			return "mount inspection failed"
		}
		if strings.HasPrefix(m.Destination, "/run/jailbox-sshd/") ||
			slices.Contains([]string{generation + "/key", generation + "/known_hosts", generation + "/ssh_config"}, *m.Source) {
			return "has unsafe authentication mounts"
		}
		for path := generation; ; path = parent(path) {
			if *m.Source == path {
				return "has unsafe authentication mounts"
			}
			if path == "/" {
				break
			}
		}
	}
	if c.Config == nil || c.Config.Env == nil {
		return "session environment inspection failed"
	}
	count := 0
	for _, env := range c.Config.Env {
		if strings.HasPrefix(env, "JAILBOX_SSH_PROXY_URL=") {
			if env != "JAILBOX_SSH_PROXY_URL="+url {
				return "has inconsistent session environment"
			}
			count++
		}
	}
	if count != 1 {
		return "has inconsistent session environment"
	}
	return ""
}

func sshContainerResult(out io.Writer, state snapshot, args []string) error {
	if len(args) != 5 {
		return errors.New("invalid SSH container inspection arguments")
	}
	name, id, generation, runtime, url := args[0], args[1], args[2], args[3], args[4]
	c, err := podman.Decode[podman.Container](state.Containers[name])
	var problem string
	switch {
	case err != nil || c == nil || !digest.MatchString(c.ID):
		problem = "container identity inspection failed"
	case c.ID != id:
		problem = "belongs to a different container"
	default:
		problem = authMounts(c, generation, runtime, url)
	}
	_, err = fmt.Fprint(out, problem)
	return err
}

func containerPolicy(state snapshot, args []string) error {
	if len(args) < 5 {
		return errors.New("invalid container policy arguments")
	}
	name, network, external, proxyIP, part := args[0], args[1], args[2], args[3], args[4]
	args = args[5:]
	c, err := podman.Decode[podman.Container](state.Containers[name])
	if c == nil || err != nil {
		return fmt.Errorf("could not inspect container properties on '%s'", name)
	}
	switch part {
	case "structure":
		if len(args) != 0 {
			break
		}
		if err := hardening(c); err != nil {
			return err
		}
		networks := []string{network}
		if external != "" {
			networks = append(networks, external)
		}
		return attachments(c, state, networks, proxyIP)
	case "proxy":
		if len(args) != 2 {
			break
		}
		if err := checkMount(c, "/etc/tinyproxy/filter", "bind", args[0], false, ""); err != nil {
			return err
		}
		if err := checkMount(c, "/etc/tinyproxy/tinyproxy.conf", "bind", args[1], false, ""); err != nil {
			return err
		}
		for _, m := range c.Mounts {
			if m.Destination != "/etc/tinyproxy/filter" && m.Destination != "/etc/tinyproxy/tinyproxy.conf" {
				return containerProperty(name, "proxy mount inventory", false)
			}
		}
		return containerProperty(name, "proxy user/port policy", c.Config != nil && c.Config.User == "tinyproxy" &&
			c.HostConfig != nil && empty(c.HostConfig.PortBindings, len(c.HostConfig.PortBindings.Value)))
	case "development":
		if len(args) >= 10 {
			if network != "" {
				if err := hardening(c); err != nil {
					return err
				}
				if err := attachments(c, state, []string{network}, ""); err != nil {
					return err
				}
			}
			return development(c, args)
		}
	}
	return errors.New("invalid container policy arguments")
}

func developmentIdentity(c *podman.Container) error {
	if c.Config == nil || c.HostConfig == nil || c.HostConfig.IDMappings == nil {
		return errors.New("could not inspect development identity")
	}
	ids := identity.FindStringSubmatch(c.Config.User)
	mapping := c.HostConfig.IDMappings
	if ids == nil || c.HostConfig.UsernsMode != "private" || len(mapping.UIDMap) == 0 || len(mapping.GIDMap) == 0 {
		return refused("invalid development identity")
	}
	uid, _ := strconv.Atoi(ids[1])
	if ids[1] != ids[2] || uid > 60000 {
		return refused("incompatible development identity")
	}
	for _, entries := range [][]string{mapping.UIDMap, mapping.GIDMap} {
		for _, entry := range entries {
			if !mappingEntry.MatchString(entry) {
				return refused("invalid development identity")
			}
		}
	}
	owner := ids[1] + ":0:1"
	if !slices.Contains(mapping.UIDMap, owner) || !slices.Contains(mapping.GIDMap, owner) {
		return refused("incompatible development user mapping")
	}
	return nil
}

func development(c *podman.Container, args []string) error {
	source, remote, home, volume, rw, generation, runtime, url, mask := args[0], args[1], args[2], args[3], args[4], args[5], args[6], args[7], args[8]
	readonly, err := strconv.Atoi(args[9])
	paths := args[10:]
	if err != nil || readonly < 0 || readonly > len(paths) || (rw != "true" && rw != "false") {
		return errors.New("invalid development mount policy")
	}
	if err := developmentIdentity(c); err != nil {
		return err
	}
	if err := checkMount(c, remote, "bind", source, rw == "true", "rprivate"); err != nil {
		return err
	}
	if err := checkMount(c, home, "volume", volume, true, ""); err != nil {
		return err
	}
	if reason := authMounts(c, generation, runtime, url); reason != "" {
		return sshRefusal(reason)
	}
	if err := checkMount(c, pathpolicy.RuntimeDirectory, "bind", generation+"/path-policy", false, ""); err != nil {
		return err
	}
	allowed := map[string]bool{pathpolicy.RuntimeDirectory: true, remote: true, home: true, "/run/jailbox-sshd": true}
	for index, path := range paths {
		dst := remote + "/" + path
		if err := checkMount(c, dst, "bind", source+"/"+path, index >= readonly, "rprivate"); err != nil {
			return err
		}
		allowed[dst] = true
	}
	// Podman exposes native masks in neither Mounts nor SecurityOpt. The
	// creation argv records intent; the live session checks the actual masks.
	if mask != "" {
		count := 0
		for i := 1; i < len(c.Config.CreateCommand); i++ {
			if c.Config.CreateCommand[i-1] == "--security-opt" && c.Config.CreateCommand[i] == mask {
				count++
			}
		}
		if err := containerProperty(c.Name, "native mask options", count == 1); err != nil {
			return err
		}
	}
	for _, m := range c.Mounts {
		gitConfig := m.Destination == home+"/.gitconfig" && m.Type == "bind" &&
			is(m.RW, false) && is(m.Source, parent(generation)+"/gitconfig")
		if !allowed[m.Destination] && !gitConfig {
			return containerProperty(c.Name, "mount inventory", false)
		}
	}
	return nil
}

func sshPublication(c *podman.Container) (int, error) {
	problem := refused("SSH port publication on '%s' is incompatible", c.Name)
	if c.HostConfig == nil {
		return 0, problem
	}
	bindings := c.HostConfig.PortBindings.Value
	ssh := bindings["2222/tcp"]
	if len(bindings) != 1 || len(ssh) != 1 || ssh[0].HostIP != "127.0.0.1" {
		return 0, problem
	}
	port, err := sshport.Parse(ssh[0].HostPort)
	if err != nil {
		return 0, problem
	}
	return port, nil
}

// Package compatibility checks the engine state read for one core phase.
package compatibility

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

type snapshot struct {
	Containers map[string]podman.Observation
	Networks   map[string]podman.Observation
	Volumes    map[string]podman.Observation
	Members    map[string][]string
}

var digest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var internalSubnet = regexp.MustCompile(`^10\.240\.([1-9]|[1-9][0-9]|1[0-9][0-9]|200)\.0/24$`)

func ValidInternalSubnet(value string) bool { return internalSubnet.MatchString(value) }

func observe(ctx context.Context, engine podman.Engine, stderr io.Writer, containers, networks, volumes []string) snapshot {
	var state snapshot
	var group sync.WaitGroup
	group.Go(func() { state.Containers = podman.Inspect(ctx, engine, stderr, "container", containers...) })
	group.Go(func() { state.Networks = podman.Inspect(ctx, engine, stderr, "network", networks...) })
	group.Go(func() { state.Volumes = podman.Inspect(ctx, engine, stderr, "volume", volumes...) })
	var membershipErr error
	// The post-start structure refresh has no volume or membership checks.
	if len(volumes) != 0 {
		group.Go(func() { state.Members, membershipErr = networkMembers(ctx, engine, networks) })
	}
	group.Wait()
	for _, entry := range state.Networks {
		if entry.Data != nil {
			podman.WriteDiagnostics(stderr, membershipErr)
			break
		}
	}
	return state
}

func lifecycleState(name string, state *podman.ContainerState) (string, error) {
	if state == nil || state.Status == "" || strings.ContainsAny(state.Status, "\n\r\t\x00") {
		return "", fmt.Errorf("could not inspect state of '%s'", name)
	}
	switch state.Status {
	case "running", "exited", "stopped", "created", "configured":
		return state.Status, nil
	default:
		return "", refused("container '%s' has unsupported state '%s'", name, state.Status)
	}
}

// Classify the full label. A label with
// trailing newlines or separators cannot be reduced to a valid digest.
func digestLabel(labels map[string]string) string {
	value := labels["jailbox.config-digest"]
	switch {
	case value == "":
		return "missing"
	case digest.MatchString(value):
		return value
	default:
		return "invalid"
	}
}

type refusal string

func (r refusal) Error() string { return string(r) }

func refused(format string, args ...any) error { return refusal(fmt.Sprintf(format, args...)) }

type sshRefusal string

func (r sshRefusal) Error() string { return string(r) }

// A partial launch can create missing dependencies only before their consumers.
func dependencies(s snapshot, names Names, egress bool) error {
	d, p := s.Containers[names.Dev].Data != nil, s.Containers[names.Proxy].Data != nil
	if !d && !p {
		return nil
	}
	selected := names.Network
	if egress {
		selected += "-internal"
	} else if p {
		return refused("proxy container exists outside requested egress mode")
	}
	if s.Networks[selected].Data == nil {
		return refused("required network is missing beneath a surviving container")
	}
	if egress && s.Networks[names.Network+"-external"].Data == nil {
		return refused("external proxy network is missing beneath a surviving container")
	}
	if d && s.Volumes[names.Home].Data == nil {
		return refused("development container has no home volume")
	}
	return nil
}

func networkPolicy(state snapshot, resources Names) (string, error) {
	networks := resources.Networks()
	var subnet string
	for _, name := range networks {
		n, err := podman.Decode[podman.Network](state.Networks[name])
		if err != nil {
			return "", fmt.Errorf("could not inspect network '%s'", name)
		}
		if n == nil {
			continue
		}
		if _, known := state.Members[name]; !known {
			return "", fmt.Errorf("could not inspect members of network '%s'", name)
		}
		for _, member := range state.Members[name] {
			if member != resources.Dev && member != resources.Proxy {
				return "", fmt.Errorf("network '%s' has unexpected container '%s'; disconnect that container from this network before retrying", name, member)
			}
		}
		if n.Driver != "bridge" {
			return "", refused("network '%s' is not a bridge", name)
		}
		if n.Internal == nil {
			return "", fmt.Errorf("could not inspect network '%s'", name)
		}
		if name != resources.Network+"-internal" {
			if *n.Internal {
				return "", refused("network '%s' has incompatible routing", name)
			}
			continue
		}
		if !*n.Internal {
			return "", refused("network '%s' has external routing", name)
		}
		dns, ipv6 := n.DNS, n.IPv6
		if dns == nil {
			dns = n.DNSEnabled
		}
		if ipv6 == nil {
			ipv6 = n.IPv6Enabled
		}
		if dns == nil || ipv6 == nil || (n.DNS != nil && n.DNSEnabled != nil && *n.DNS != *n.DNSEnabled) ||
			(n.IPv6 != nil && n.IPv6Enabled != nil && *n.IPv6 != *n.IPv6Enabled) {
			return "", errors.New("could not inspect internal network settings")
		}
		if *dns || *ipv6 || len(n.Subnets) != 1 {
			return "", refused("internal network DNS, IPv6, or subnets changed")
		}
		subnet = n.Subnets[0].Subnet
		if !internalSubnet.MatchString(subnet) {
			return "", refused("unexpected internal subnet")
		}
	}
	return subnet, nil
}

// Podman 4.9 and 5.x ignore absent networks in these inclusive filters. Keep the list scoped to its known
// networks, and use each returned container's attachments to identify where
// it belongs. In particular, this includes stopped foreign containers.
func networkMembers(ctx context.Context, engine podman.Engine, names []string) (map[string][]string, error) {
	members := make(map[string][]string, len(names))
	if len(names) == 0 {
		return members, nil
	}
	args := []string{"ps", "-a", "--format", "json"}
	for _, name := range names {
		args = append(args, "--filter", "network="+name)
		members[name] = nil
	}
	data, err := engine.Output(ctx, args...)
	if err != nil {
		return nil, err
	}
	var containers []struct{ Names, Networks []string }
	if err := json.Unmarshal(data, &containers); err != nil || containers == nil {
		return nil, errors.New("invalid Podman network membership report")
	}
	for _, c := range containers {
		if len(c.Names) != 1 || c.Names[0] == "" || strings.ContainsAny(c.Names[0], "\r\n\x00") {
			return nil, errors.New("invalid Podman network member")
		}
		matched := false
		for _, network := range c.Networks {
			if _, requested := members[network]; requested {
				members[network] = append(members[network], c.Names[0])
				matched = true
			}
		}
		if !matched {
			return nil, errors.New("Podman network member has no matching attachment")
		}
	}
	return members, nil
}

// Check all network roles, including survivors of a different egress mode.
// The home has a separate retention policy and carries no configuration digest.
func (s snapshot) CheckDigest(want string, names Names) error {
	if !digest.MatchString(want) {
		return errors.New("invalid configuration digest")
	}
	var reasons []string
	for _, name := range append([]string{names.Dev, names.Proxy}, names.Networks()...) {
		kind := "network"
		entries := s.Networks
		if name == names.Dev || name == names.Proxy {
			kind = "container"
			entries = s.Containers
		}
		entry, ok := entries[name]
		if !ok || entry.Error != "" {
			return fmt.Errorf("could not determine whether %s '%s' exists with Podman", kind, name)
		}
		if entry.Data == nil {
			continue
		}
		var labels map[string]string
		if kind == "container" {
			c, err := podman.Decode[podman.Container](entry)
			if err != nil || c.Config == nil || !c.Config.Labels.Set {
				return fmt.Errorf("could not inspect configuration digest on container '%s'; no sandbox resources were changed", name)
			}
			labels = c.Config.Labels.Value
		} else {
			n, err := podman.Decode[podman.Network](entry)
			if err != nil {
				return fmt.Errorf("could not inspect configuration digest on network '%s'", name)
			}
			labels = n.Labels
		}
		var reason string
		switch digestLabel(labels) {
		case want:
			continue
		case "missing":
			reason = "no configuration digest label"
		case "invalid":
			reason = "a malformed configuration digest label"
		default:
			reason = "a digest from a different configuration or jailbox version"
		}
		reasons = append(reasons, fmt.Sprintf("%s '%s' carries %s", kind, name, reason))
	}
	if len(reasons) > 0 {
		return refusal(strings.Join(reasons, "; "))
	}
	return nil
}

type Snapshot = snapshot
type Refusal = refusal
type SSHRefusal = sshRefusal

// Names identifies the project's Podman resources. Network is the base for all network roles.
type Names struct{ Dev, Proxy, Network, Home string }

// Networks includes the plain network and both egress roles in inspection order.
func (n Names) Networks() []string {
	return []string{n.Network, n.Network + "-internal", n.Network + "-external"}
}

// ObservationScope controls whether to inspect home retention and network membership.
type ObservationScope int

const (
	FullInventory ObservationScope = iota
	PostStart
)

func Observe(ctx context.Context, engine podman.Engine, n Names, scope ObservationScope) Snapshot {
	var volumes []string
	if scope != PostStart {
		volumes = []string{n.Home}
	}
	return observe(ctx, engine, os.Stderr, []string{n.Dev, n.Proxy}, n.Networks(), volumes)
}

func (s snapshot) Network(n Names, egress bool) (string, error) {
	subnet, err := networkPolicy(s, n)
	if err != nil {
		return "", err
	}
	return subnet, dependencies(s, n, egress)
}

func (s snapshot) Port(name string) (int, error) {
	c, err := podman.Decode[podman.Container](s.Containers[name])
	if err != nil || c == nil {
		return 0, fmt.Errorf("could not inspect SSH port publication on '%s'", name)
	}
	return sshPublication(c)
}

func (s snapshot) State(name string) (string, error) {
	c, err := podman.Decode[podman.Container](s.Containers[name])
	if err != nil {
		return "", fmt.Errorf("could not determine whether container '%s' exists with Podman", name)
	}
	if c == nil {
		return "absent", nil
	}
	return lifecycleState(name, c.State)
}

func (s snapshot) Gateway(name, external string) string {
	c, err := podman.Decode[podman.Container](s.Containers[name])
	if err == nil && c != nil && c.NetworkSettings != nil {
		if e := c.NetworkSettings.Networks[external]; e != nil && gateway.MatchString(e.Gateway) {
			return e.Gateway
		}
	}
	return ""
}

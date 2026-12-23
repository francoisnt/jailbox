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

	"github.com/francoisnt/jailbox/host/core/internal/podman"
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

func lifecycleState(state *podman.ContainerState) string {
	if state == nil || state.Status == "" || strings.ContainsAny(state.Status, "\n\r\t\x00") {
		return "unreadable"
	}
	switch state.Status {
	case "running", "exited", "stopped", "created", "configured":
		return "usable:" + state.Status
	default:
		return "unsupported:" + state.Status
	}
}

// Only the metadata used to orchestrate checks is returned to Bash. Exact
// engine strings, such as mount sources, are compared in Go.
func facts(out io.Writer, state snapshot, external string) error {
	for name, entry := range state.Containers {
		ctr, err := podman.Decode[podman.Container](entry)
		result := "absent"
		if err != nil {
			result = "failed"
		} else if ctr != nil {
			lifecycle := lifecycleState(ctr.State)
			address := ""
			if ctr.NetworkSettings != nil {
				if endpoint := ctr.NetworkSettings.Networks[external]; endpoint != nil && gateway.MatchString(endpoint.Gateway) {
					address = endpoint.Gateway
				}
			}
			result = strings.Join([]string{"present", lifecycle, address}, "\t")
		}
		if _, err := fmt.Fprintf(out, "container:%s\t%s\n", name, result); err != nil {
			return err
		}
	}
	for name, entry := range state.Networks {
		network, err := podman.Decode[podman.Network](entry)
		result := "absent"
		if err != nil {
			result = "failed"
		} else if network != nil {
			subnet := ""
			if len(network.Subnets) == 1 && internalSubnet.MatchString(network.Subnets[0].Subnet) {
				subnet = network.Subnets[0].Subnet
			}
			result = strings.Join([]string{"present", subnet}, "\t")
		}
		if _, err := fmt.Fprintf(out, "network:%s\t%s\n", name, result); err != nil {
			return err
		}
	}
	for name, entry := range state.Volumes {
		volume, err := podman.Decode[podman.Volume](entry)
		result := "absent"
		if err != nil {
			result = "failed"
		} else if volume != nil {
			retention, generation := "unreadable", "invalid"
			if volume.Labels.Set {
				labels := volume.Labels.Value
				retention = podman.Retention(labels)
				value, set := labels["jailbox.home-generation"]
				switch {
				case !set || value == "plain":
					generation = "plain"
				case digest.MatchString(value):
					generation = value
				}
			}
			result = strings.Join([]string{"present", retention, generation}, "\t")
		}
		if _, err := fmt.Fprintf(out, "volume:%s\t%s\n", name, result); err != nil {
			return err
		}
	}
	return nil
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

func writeResult(out io.Writer, err error) error {
	var refuse refusal
	var ssh sshRefusal
	switch {
	case errors.As(err, &ssh):
		_, err = fmt.Fprintln(out, "ssh", ssh)
	case errors.As(err, &refuse):
		_, err = fmt.Fprintln(out, "refuse", refuse)
	case err == nil:
		_, err = fmt.Fprintln(out, "ok")
	}
	return err
}

// A partial launch can create missing dependencies only before their consumers.
func dependencies(s snapshot, dev, proxy, network, home string, egress bool) error {
	d, p := s.Containers[dev].Data != nil, s.Containers[proxy].Data != nil
	if !d && !p {
		return nil
	}
	selected := network
	if egress {
		selected += "-internal"
	} else if p {
		return refused("proxy container exists outside requested egress mode")
	}
	if s.Networks[selected].Data == nil {
		return refused("required network is missing beneath a surviving container")
	}
	if egress && s.Networks[network+"-external"].Data == nil {
		return refused("external proxy network is missing beneath a surviving container")
	}
	if d && s.Volumes[home].Data == nil {
		return refused("development container has no home volume")
	}
	return nil
}

func networkPolicy(state snapshot, dev, proxy, network string) (string, error) {
	names := []string{network, network + "-internal", network + "-external"}
	var subnet string
	for _, name := range names {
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
			if member != dev && member != proxy {
				return "", fmt.Errorf("network '%s' has unexpected container '%s'; disconnect that container from this network before retrying", name, member)
			}
		}
		if n.Driver != "bridge" {
			return "", refused("network '%s' is not a bridge", name)
		}
		if n.Internal == nil {
			return "", fmt.Errorf("could not inspect network '%s'", name)
		}
		if name != network+"-internal" {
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

func Run(ctx context.Context, operation string, args []string, in io.Reader, out io.Writer) error {
	if operation == "observe-project" {
		if len(args) != 3 && len(args) != 4 {
			return errors.New("invalid project observation arguments")
		}
		networks := []string{args[2], args[2] + "-internal", args[2] + "-external"}
		state := observe(ctx, podman.CLI{}, os.Stderr, args[:2], networks, args[3:])
		if err := json.NewEncoder(out).Encode(state); err != nil {
			return err
		}
		return facts(out, state, networks[2])
	}
	var state snapshot
	if err := json.NewDecoder(in).Decode(&state); err != nil {
		return fmt.Errorf("could not read project observation: %w", err)
	}
	switch operation {
	case "digest-policy":
		if len(args) == 4 {
			return writeResult(out, checkDigest(state, args[0], args[1], args[2], args[3]))
		}
	case "network-policy":
		if len(args) == 5 {
			subnet, err := networkPolicy(state, args[0], args[1], args[2])
			if err == nil {
				err = dependencies(state, args[0], args[1], args[2], args[3], args[4] != "")
			}
			if err == nil {
				_, err = fmt.Fprintln(out, "ok", subnet)
				return err
			}
			return writeResult(out, err)
		}
	case "container-policy":
		return writeResult(out, containerPolicy(state, args))
	case "ssh-container":
		return sshContainerResult(out, state, args)
	case "ssh-publication":
		if len(args) == 1 {
			name := args[0]
			c, err := podman.Decode[podman.Container](state.Containers[name])
			if err != nil || c == nil {
				return fmt.Errorf("could not inspect SSH port publication on '%s'", name)
			}
			port, err := sshPublication(c)
			if err != nil {
				return writeResult(out, err)
			}
			_, err = fmt.Fprintln(out, "ok", port)
			return err
		}
	}
	return errors.New("invalid project observation operation or arguments")
}

// Check all network roles, including survivors of a different egress mode.
// The home has a separate retention policy and carries no configuration digest.
func checkDigest(s snapshot, want, dev, proxy, network string) error {
	if !digest.MatchString(want) {
		return errors.New("invalid configuration digest")
	}
	var reasons []string
	for _, name := range []string{dev, proxy, network, network + "-internal", network + "-external"} {
		kind := "network"
		entries := s.Networks
		if name == dev || name == proxy {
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

func Observe(ctx context.Context, engine podman.Engine, dev, proxy, network string, volumes ...string) Snapshot {
	return observe(ctx, engine, os.Stderr, []string{dev, proxy}, []string{network, network + "-internal", network + "-external"}, volumes)
}
func (s snapshot) CheckDigest(want, dev, proxy, network string) error {
	return checkDigest(s, want, dev, proxy, network)
}
func (s snapshot) Network(dev, proxy, network, home string, egress bool) (string, error) {
	subnet, err := networkPolicy(s, dev, proxy, network)
	if err != nil {
		return "", err
	}
	return subnet, dependencies(s, dev, proxy, network, home, egress)
}
func (s snapshot) Check(args ...string) error              { return containerPolicy(s, args) }
func (s snapshot) SSH(out io.Writer, args ...string) error { return sshContainerResult(out, s, args) }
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
	kind, value, _ := strings.Cut(lifecycleState(c.State), ":")
	switch kind {
	case "usable":
		return value, nil
	case "unsupported":
		return "", refused("container '%s' has unsupported state '%s'", name, value)
	}
	return "", fmt.Errorf("could not inspect state of '%s'", name)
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

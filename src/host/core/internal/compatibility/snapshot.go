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

// Only the metadata used to orchestrate checks is returned to Bash. Exact
// engine strings, such as mount sources, are compared in Go.
func facts(out io.Writer, state snapshot, external string) error {
	for name, entry := range state.Containers {
		ctr, err := podman.Decode[podman.Container](entry)
		result := "absent"
		if err != nil {
			result = "failed"
		} else if ctr != nil {
			hash, lifecycle := "unreadable", "unreadable"
			if ctr.Config != nil && ctr.Config.Labels.Set {
				hash = digestLabel(ctr.Config.Labels.Value)
			}
			if ctr.State != nil && ctr.State.Status != "" && !strings.ContainsAny(ctr.State.Status, "\n\r\t\x00") {
				lifecycle = ctr.State.Status
			}
			address := ""
			if ctr.NetworkSettings != nil {
				if endpoint := ctr.NetworkSettings.Networks[external]; endpoint != nil && gateway.MatchString(endpoint.Gateway) {
					address = endpoint.Gateway
				}
			}
			result = strings.Join([]string{"present", hash, lifecycle, address}, "\t")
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
			result = strings.Join([]string{"present", digestLabel(network.Labels), subnet}, "\t")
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
				retention = "false"
				if value, ok := labels["jailbox.ephemeral-home"]; ok {
					switch value {
					case "true", "false":
						retention = value
					default:
						retention = "corrupt"
					}
				}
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

// Classify the full label before exposing facts to Bash. A label with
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
	case "network-policy":
		if len(args) == 3 {
			subnet, err := networkPolicy(state, args[0], args[1], args[2])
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

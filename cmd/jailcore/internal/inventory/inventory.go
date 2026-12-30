// Package inventory observes project resources without evaluating launch policy.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

type Target struct{ Kind, Name string }

func (t Target) String() string    { return t.Kind + ":" + t.Name }
func Container(name string) Target { return Target{"container", name} }
func Network(name string) Target   { return Target{"network", name} }
func Volume(name string) Target    { return Target{"volume", name} }
func Image(name string) Target     { return Target{"image", name} }

type Inventory struct {
	ctx    context.Context
	engine podman.Mutable
	out    io.Writer
}

// Group only networks. The project has just two containers and listing
// unrelated volumes races with other projects removing their homes.
func (i Inventory) present(targets []Target, group bool) ([]Target, error) {
	var networks map[string]bool
	if group {
		data, err := i.engine.Output(i.ctx, "network", "ls", "--format", "json")
		var rows []struct{ Name string }
		if err != nil || json.Unmarshal(data, &rows) != nil || rows == nil {
			return nil, errors.New("could not determine whether networks exist with Podman")
		}
		networks = make(map[string]bool)
		for _, row := range rows {
			if row.Name == "" || networks[row.Name] {
				return nil, errors.New("invalid Podman network listing")
			}
			networks[row.Name] = true
		}
	}
	var result []Target
	for _, target := range targets {
		kind, name := target.Kind, target.Name
		var found bool
		if kind == "network" && networks != nil {
			found = networks[name]
		} else {
			var err error
			found, err = podman.Exists(i.ctx, i.engine, kind, name)
			if err != nil {
				return nil, fmt.Errorf("could not determine whether %s '%s' exists with Podman", kind, name)
			}
		}
		if found {
			result = append(result, target)
		}
	}
	return result, nil
}

func (i Inventory) Status(dev string, targets []Target) (string, error) {
	found, err := i.present(targets, false)
	if err != nil {
		return "", errors.New("could not inspect project resource inventory")
	}
	if len(found) == 0 {
		return "absent", nil
	}
	if slices.Contains(found, Container(dev)) {
		var row struct{ State *struct{ Running *bool } }
		if err := i.inspect("container", dev, &row); err != nil || row.State == nil || row.State.Running == nil {
			return "", errors.New("could not inspect development container state")
		}
		if *row.State.Running {
			return "running", nil
		}
	}
	return "stopped", nil
}

func (i Inventory) inspect(kind, name string, dest any) error {
	entry := podman.Inspect(i.ctx, i.engine, io.Discard, kind, name)[name]
	if entry.Error != "" || entry.Data == nil {
		return fmt.Errorf("could not inspect %s '%s'", kind, name)
	}
	return json.Unmarshal(entry.Data, dest)
}

func (i Inventory) mutate(role string, args ...string) error {
	return podman.Mutate(i.ctx, i.engine, i.out, os.Stderr, role, args...)
}

func (i Inventory) remove(target Target) error {
	kind, name := target.Kind, target.Name
	var err error
	if kind == "container" {
		// Stop can fail even when the container is already stopped.
		// Plain rm still refuses a running container.
		if stopErr := i.mutate("stop "+name, "stop", name); stopErr != nil {
			fmt.Fprintln(os.Stderr, stopErr)
		}
		err = i.mutate("remove "+kind+" "+name, "rm", name)
	} else {
		err = i.mutate("remove "+kind+" "+name, kind, "rm", name)
	}
	if err == nil {
		return nil
	}
	// A target may vanish after preflight. Only confirmed absence allows
	// continuing to its dependencies.
	if found, probe := podman.Exists(i.ctx, i.engine, kind, name); probe != nil || found {
		return fmt.Errorf("could not remove %s '%s' or confirm its absence; retry the cleanup after resolving the error", kind, name)
	}
	return nil
}

func New(ctx context.Context, engine podman.Mutable) Inventory {
	return Inventory{ctx, engine, os.Stdout}
}

func (i Inventory) Present(targets []Target) ([]Target, error) { return i.present(targets, true) }
func (i Inventory) State(name string) (string, error) {
	var row struct{ State *podman.ContainerState }
	if err := i.inspect("container", name, &row); err != nil || row.State == nil || row.State.Status == "" {
		return "", errors.New("could not inspect container state")
	}
	return row.State.Status, nil
}

func (i Inventory) Storage(name string) (string, error) {
	var v podman.Volume
	err := i.inspect("volume", name, &v)
	if err != nil || v.Mountpoint == "" || strings.ContainsAny(v.Mountpoint, "\n\r") {
		return "", errors.New("could not inspect home storage")
	}
	return v.Mountpoint, nil
}

func (i Inventory) Retention(name string) (string, error) {
	var v podman.Volume
	err := i.inspect("volume", name, &v)
	if err != nil || !v.Labels.Set {
		return "", fmt.Errorf("could not inspect retention metadata for home '%s'; resolve the inspection failure before choosing recovery", name)
	}
	return podman.Retention(v.Labels.Value), nil
}

func (i Inventory) Mounts(name string) (string, error) {
	var row struct{ Mounts json.RawMessage }
	if err := i.inspect("container", name, &row); err != nil || len(row.Mounts) == 0 || row.Mounts[0] != '[' {
		return "", errors.New("could not inspect forwarding mounts")
	}
	return string(row.Mounts), nil
}

type Home struct{ Name, Ephemeral, Generation string }

func (i Inventory) CreateHome(h Home) error {
	return i.mutate("home-creation-and-ownership", "volume", "create", "--label", "jailbox.ephemeral-home="+h.Ephemeral, "--label", "jailbox.home-generation="+h.Generation, "--opt", "o=uid=0,gid=0", h.Name)
}

func (i Inventory) Remove(targets []Target) error {
	for _, t := range targets {
		if err := i.remove(t); err != nil {
			return err
		}
	}
	return nil
}

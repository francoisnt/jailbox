// Package inventory observes project resources without evaluating launch policy.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/podman"
)

type inventory struct {
	ctx    context.Context
	engine podman.Mutable
	out    io.Writer
}

// Group only networks. The project has just two containers and listing
// unrelated volumes races with other projects removing their homes.
func (i inventory) present(targets []string, group bool) ([]string, error) {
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
	var result []string
	for _, target := range targets {
		kind, name, _ := strings.Cut(target, ":")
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

func (i inventory) status(targets []string) (string, error) {
	found, err := i.present(targets, false)
	if err != nil {
		return "", errors.New("could not inspect project resource inventory")
	}
	if len(found) == 0 {
		return "absent", nil
	}
	if found[0] == targets[0] {
		name := strings.TrimPrefix(targets[0], "container:")
		var row struct{ State *struct{ Running *bool } }
		if err := i.inspect("container", name, &row); err != nil || row.State == nil || row.State.Running == nil {
			return "", errors.New("could not inspect development container state")
		}
		if *row.State.Running {
			return "running", nil
		}
	}
	return "stopped", nil
}

func (i inventory) inspect(kind, name string, dest any) error {
	entry := podman.Inspect(i.ctx, i.engine, io.Discard, kind, name)[name]
	if entry.Error != "" || entry.Data == nil {
		return fmt.Errorf("could not inspect %s '%s'", kind, name)
	}
	return json.Unmarshal(entry.Data, dest)
}

func (i inventory) mutate(role string, args ...string) error {
	return podman.Mutate(i.ctx, i.engine, i.out, os.Stderr, role, args...)
}

func (i inventory) remove(target string) error {
	kind, name, _ := strings.Cut(target, ":")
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

func (i inventory) run(args []string) (string, error) {
	if len(args) < 2 {
		return "", errors.New("missing inventory arguments")
	}
	op, args := args[0], args[1:]
	name := args[0]
	switch op {
	case "status":
		return i.status(args)
	case "present":
		targets, err := i.present(args, true)
		return strings.Join(targets, "\n"), err
	case "exists":
		if len(args) != 2 {
			break
		}
		found, err := podman.Exists(i.ctx, i.engine, name, args[1])
		return fmt.Sprint(found), err
	case "state":
		var row struct{ State *podman.ContainerState }
		if err := i.inspect("container", name, &row); err != nil || row.State == nil || row.State.Status == "" {
			return "", errors.New("could not inspect container state")
		}
		return row.State.Status, nil
	case "retention", "storage":
		var v podman.Volume
		err := i.inspect("volume", name, &v)
		if op == "storage" {
			if err != nil || v.Mountpoint == "" || strings.ContainsAny(v.Mountpoint, "\n\r") {
				return "", errors.New("could not inspect home storage")
			}
			return v.Mountpoint, nil
		}
		if err != nil || !v.Labels.Set {
			return "", fmt.Errorf("could not inspect retention metadata for home '%s'; resolve the inspection failure before choosing recovery", name)
		}
		return podman.Retention(v.Labels.Value), nil
	case "mounts":
		var row struct{ Mounts json.RawMessage }
		if err := i.inspect("container", name, &row); err != nil || len(row.Mounts) == 0 || row.Mounts[0] != '[' {
			return "", errors.New("could not inspect forwarding mounts")
		}
		return string(row.Mounts), nil
	case "create-home":
		if len(args) != 3 {
			break
		}
		return "", i.mutate("home-creation-and-ownership", "volume", "create", "--label", "jailbox.ephemeral-home="+args[1], "--label", "jailbox.home-generation="+args[2], "--opt", "o=uid=0,gid=0", name)
	case "remove":
		for _, target := range args {
			if err := i.remove(target); err != nil {
				return "", err
			}
		}
		return "", nil
	}
	return "", errors.New("invalid inventory operation")
}

func Present(ctx context.Context, engine podman.Mutable, targets []string) ([]string, error) {
	return (inventory{ctx, engine, os.Stdout}).present(targets, true)
}
func Query(ctx context.Context, engine podman.Mutable, op string, args ...string) (string, error) {
	return (inventory{ctx, engine, os.Stdout}).run(append([]string{op}, args...))
}

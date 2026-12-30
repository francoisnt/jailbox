package commands

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
)

func (l *launch) removeAttempt(target inventory.Target) error {
	kind, name := target.Kind, target.Name
	present, err := podman.Exists(l.ctx, l.engine, kind, name)
	if err != nil || !present {
		return err
	}
	return l.ops.RollbackRemove(l.ctx, target)
}

func (l *launch) survivor(name string) bool {
	present, err := podman.Exists(l.ctx, l.engine, "container", name)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: could not inspect '%s'; dependencies retained.\n", name)
		return true
	}
	if present {
		state, err := l.inventory().State(name)
		if err != nil {
			state = "unknown"
		}
		fmt.Fprintf(os.Stderr, "Retained container '%s': %s.\n", name, state)
	}
	return present
}

func (l *launch) restoreTags() bool {
	failed := false
	for tag, previous := range l.tags {
		current, err := l.ops.ImageTag(l.ctx, tag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: rollback could not inspect project image tag '%s'.\n", tag)
			failed = true
			continue
		}
		if current == previous {
			continue
		}
		if previous != "" {
			err = l.ops.RestoreTag(l.ctx, resources.Tag{ID: previous, Name: tag})
		} else {
			err = l.ops.RemoveTag(l.ctx, resources.Tag{ID: current, Name: tag})
		}
		if err != nil {
			failed = true
			fmt.Fprintf(os.Stderr, "Error: rollback could not restore project image tag '%s'.\n", tag)
		}
	}
	fmt.Fprintf(os.Stderr, "On the host, open '%s/clone/.git/config' in a text editor.\nRename or remove the [remote \"jailbox-check\"] section in that file.\n%s\n", l.relay, relaunch)
	return failed
}

func (l *launch) rollback() {
	l.ctx = context.WithoutCancel(l.ctx)
	failed, drained := false, true
	if l.provider != "" {
		if err := os.Remove(l.provider); err != nil {
			failed = true
			fmt.Fprintln(os.Stderr, "Error: could not remove temporary home setup material:", err)
		}
	}
	if l.forwarding {
		if err := l.retire(); err != nil {
			failed = true
			drained = false
			fmt.Fprintln(os.Stderr, "Error: rollback could not retire host forwarding state.", err)
		}
	}
	// A failed creation may still have published a container. A stopped or
	// unreadable survivor needs its credentials, mounts and network on retry.
	remove := func(name string) {
		if slices.Contains(l.attempted, inventory.Container(name)) {
			if err := l.removeAttempt(inventory.Container(name)); err != nil {
				failed = true
				fmt.Fprintf(os.Stderr, "Error: cleanup could not remove '%s'; dependencies retained. %v\n", name, err)
			}
		}
	}
	remove(l.dev)
	dev := l.survivor(l.dev)
	if !dev {
		remove(l.proxy)
	} else if slices.Contains(l.attempted, inventory.Container(l.proxy)) {
		fmt.Fprintf(os.Stderr, "Retained dependency '%s' for surviving development container.\n", l.proxy)
	}
	proxy := l.survivor(l.proxy)
	removed := false
	for _, target := range slices.Backward(l.attempted) {
		kind := target.Kind
		if kind == "container" || kind == "volume" && l.retainHome {
			continue
		}
		if dev || proxy && kind != "volume" {
			fmt.Fprintf(os.Stderr, "Retained dependency '%s'.\n", target)
			continue
		}
		if err := l.removeAttempt(target); err != nil {
			failed = true
			fmt.Fprintf(os.Stderr, "Error: cleanup retained '%s'. %v\n", target, err)
		} else if kind == "volume" {
			removed = true
		}
	}
	if !dev && drained {
		if err := l.registration.Rollback(l.ctx, l.relay, l.git, l.project, os.Stderr); err != nil {
			failed, drained = true, false
			fmt.Fprintf(os.Stderr, "Error: incomplete host review registration rollback. Retained relay state in %q. %v\n", l.relay, err)
		}
	} else if l.registration.Changed() {
		fmt.Fprintf(os.Stderr, "Retained host review registration %q in %q because the sandbox or relay may still be active.\n", l.registration.Remote.Name, l.project)
	}
	for _, path := range slices.Backward(l.paths) {
		needed := dev
		switch path {
		case l.dir:
			needed = dev || proxy
		case l.dir + "/tinyproxy-filter", l.dir + "/tinyproxy.conf":
			needed = proxy
		case l.relay, l.relay + "/clone":
			needed = dev || !drained
		}
		if needed {
			fmt.Fprintf(os.Stderr, "Retained launch material '%s' for recovery.\n", path)
			continue
		}
		if err := l.removePath(path); err != nil {
			failed = true
			fmt.Fprintf(os.Stderr, "Error: cleanup retained host material '%s'. %v\n", path, err)
		}
	}
	if l.collision {
		failed = l.restoreTags() || failed
	}
	if l.setupActive {
		if !removed || failed {
			if err := l.observe(false); err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				return
			}
			exists, err := resources.SSHExists(l.dir)
			if failed && (exists || err != nil || !missing(l.forward)) {
				fmt.Fprintln(os.Stderr, "Fix the setup error.", l.stopAdvice())
				return
			}
			if l.retention != "" {
				fmt.Fprintln(os.Stderr, relaunch)
				return
			}
		}
		fmt.Fprintln(os.Stderr, "Fix the setup error, then relaunch to create a new home.", relaunch)
	} else if !l.collision || failed || dev || proxy {
		if present, err := podman.Exists(l.ctx, l.engine, "volume", l.home); err != nil {
			fmt.Fprintln(os.Stderr, "Could not inspect home retention; resolve the engine error before choosing recovery.")
			return
		} else if present {
			l.retention, err = l.inventory().Retention(l.home)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return
			}
		} else {
			l.retention = ""
		}
		fmt.Fprintln(os.Stderr, l.stopAdvice())
	}
}

func (l *launch) removePath(path string) error {
	if path == l.dir {
		err := os.Remove(path)
		if os.IsNotExist(err) || errors.Is(err, syscall.ENOTEMPTY) {
			return nil
		}
		return err
	}
	return os.RemoveAll(path)
}

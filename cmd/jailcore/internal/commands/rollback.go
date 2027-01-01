package commands

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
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
	for tag, previous := range l.changes.tags {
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
	fmt.Fprintf(os.Stderr, "On the host, open '%s/clone/.git/config' in a text editor.\nRename or remove the [remote \"jailbox-check\"] section in that file.\n%s\n", l.paths.relay, relaunch)
	return failed
}

func (l *launch) rollback() {
	l.ctx = context.WithoutCancel(l.ctx)
	failed, drained := false, true
	if l.home.provider != "" {
		if err := os.Remove(l.home.provider); err != nil {
			failed = true
			fmt.Fprintln(os.Stderr, "Error: could not remove temporary home setup material:", err)
		}
	}
	if l.changes.forwarding {
		if err := l.retire(); err != nil {
			failed = true
			drained = false
			fmt.Fprintln(os.Stderr, "Error: rollback could not retire host forwarding state.", err)
		}
	}
	// A failed creation may still have published a container. A stopped or
	// unreadable survivor needs its credentials, mounts and network on retry.
	remove := func(name string) {
		if slices.Contains(l.changes.attempted, inventory.Container(name)) {
			if err := l.removeAttempt(inventory.Container(name)); err != nil {
				failed = true
				fmt.Fprintf(os.Stderr, "Error: cleanup could not remove '%s'; dependencies retained. %v\n", name, err)
			}
		}
	}
	remove(l.names.Dev)
	dev := l.survivor(l.names.Dev)
	if !dev {
		remove(l.names.Proxy)
	} else if slices.Contains(l.changes.attempted, inventory.Container(l.names.Proxy)) {
		fmt.Fprintf(os.Stderr, "Retained dependency '%s' for surviving development container.\n", l.names.Proxy)
	}
	proxy := l.survivor(l.names.Proxy)
	removed := false
	for _, target := range slices.Backward(l.changes.attempted) {
		kind := target.Kind
		if kind == "container" || kind == "volume" && l.home.retain {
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
	// A reused sandbox cannot use a new registration while Git is suspended.
	if !dev && drained || l.identityCheck.Pending && l.state.dev != "absent" {
		if err := l.changes.registration.Rollback(l.ctx, l.paths.relay, l.git, l.project, os.Stderr); err != nil {
			failed, drained = true, false
			fmt.Fprintf(os.Stderr, "Error: incomplete host review registration rollback. Retained relay state in %q. %v\n", l.paths.relay, err)
		}
	} else if l.changes.registration.Changed() {
		fmt.Fprintf(os.Stderr, "Retained host review registration %q in %q because the sandbox or relay may still be active.\n", l.changes.registration.Remote.Name, l.project)
	}
	if !dev && drained {
		if err := l.changes.filled.Rollback(l.ctx, l.paths.relay, os.Stderr); err != nil {
			failed, drained = true, false
			fmt.Fprintln(os.Stderr, "Error: could not roll back initial Git relay copies.", err)
		}
	}
	for _, path := range slices.Backward(l.changes.paths) {
		needed := dev
		switch path {
		case l.paths.dir + "/tinyproxy-filter", l.paths.dir + "/tinyproxy.conf":
			needed = proxy
		case l.paths.relay, l.paths.relay + "/clone":
			needed = dev || !drained
		}
		if needed {
			fmt.Fprintf(os.Stderr, "Retained launch material '%s' for recovery.\n", path)
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			failed = true
			fmt.Fprintf(os.Stderr, "Error: cleanup retained host material '%s'. %v\n", path, err)
		}
	}
	// A setup script can already have saved work through this mount.
	if !dev && l.changes.portal {
		if err := resources.RemoveEmptyPortal(l.paths.portal); err != nil {
			failed = true
			fmt.Fprintln(os.Stderr, "Retained portal:", err)
		}
	}
	// Only a first launch owns the record. Keep it if any resource
	// survived, cleanup was uncertain, or host files remain.
	if l.changes.identity && !failed && !dev && !proxy && !l.home.retain {
		filled, err := resources.PortalHasFiles(l.paths.portal)
		var files []os.DirEntry
		if err == nil && !filled {
			files, err = os.ReadDir(l.paths.dir)
		}
		if err == nil && len(files) == 1 && files[0].Name() == projectidentity.File {
			err = os.Remove(filepath.Join(l.paths.dir, projectidentity.File))
			if err == nil && l.changes.stateDir {
				err = os.Remove(l.paths.dir)
			}
		}
		if err != nil {
			failed = true
			fmt.Fprintln(os.Stderr, "Error: could not clean up project identity:", err)
		}
	}
	if l.changes.collision {
		failed = l.restoreTags() || failed
	}
	if l.home.active {
		if !removed || failed {
			if err := l.observe(false); err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				return
			}
			exists, err := resources.SSHExists(l.paths.dir)
			if failed && (exists || err != nil || !missing(l.paths.forward)) {
				fmt.Fprintln(os.Stderr, "Fix the setup error.", l.stopAdvice())
				return
			}
			if l.state.retention != "" {
				fmt.Fprintln(os.Stderr, relaunch)
				return
			}
		}
		fmt.Fprintln(os.Stderr, "Fix the setup error, then relaunch to create a new home.", relaunch)
	} else if !l.changes.collision || failed || dev || proxy {
		if present, err := podman.Exists(l.ctx, l.engine, "volume", l.names.Home); err != nil {
			fmt.Fprintln(os.Stderr, "Could not inspect home retention; resolve the engine error before choosing recovery.")
			return
		} else if present {
			l.state.retention, err = l.inventory().Retention(l.names.Home)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return
			}
		} else {
			l.state.retention = ""
		}
		fmt.Fprintln(os.Stderr, l.stopAdvice())
	}
}

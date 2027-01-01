package commands

import (
	"errors"
	"fmt"
	"os"
	"slices"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
)

const resetWarning = "Reset permanently deletes all home contents but preserves the sandbox Git clone and portal."
const cleanWarning = "Save your work first. 'jailbox --clean' permanently deletes this project's home, portal and runtime state and the sandbox Git clone, including uncommitted work and unpublished commits. It also removes the three derived image names."

func missing(path string) bool { _, err := os.Lstat(path); return errors.Is(err, os.ErrNotExist) }

func (m *machine) teardown(action string) error {
	if err := require("podman"); err != nil {
		return err
	}
	clean := action == "--clean"
	targets := m.targets()
	if clean {
		targets = append(targets, inventory.Image(m.names.Dev+"-image"), inventory.Image(m.names.Proxy), inventory.Image(m.names.Dev+"-dev"))
	}
	present, err := m.inventory().Present(targets)
	if err != nil {
		return err
	}
	keep := false
	if !clean && slices.Contains(present, inventory.Volume(m.names.Home)) {
		policy, err := m.inventory().Retention(m.names.Home)
		if err != nil {
			return err
		}
		keep = action == "stop" && policy != "true"
		if keep {
			if policy == "corrupt" {
				fmt.Fprintf(os.Stderr, "Warning: home '%s' has corrupt retention metadata; preserving it.\n", m.names.Home)
			}
			present = slices.DeleteFunc(present, func(target inventory.Target) bool { return target == inventory.Volume(m.names.Home) })
		}
	}
	if clean {
		_, err = fmt.Fprintln(os.Stderr, "Warning:", cleanWarning)
	} else if action == "reset" {
		_, err = fmt.Fprintln(os.Stderr, "Warning:", resetWarning)
	}
	if err != nil {
		return err
	}
	if err = m.retire(); err != nil {
		return err
	}
	if clean {
		fmt.Println("🧹 Cleaning up...")
	} else if len(present) > 0 {
		fmt.Println("🛑 Stopping jailbox...")
	}
	if len(present) > 0 {
		if err = m.inventory().Remove(present); err != nil {
			return err
		}
	}
	// Plain container removal (or confirmed absence) precedes any host Git.
	if clean {
		if !missing(m.paths.relay) {
			if err = fault.Do("git-clean", func() error { return gitrelay.RemoveReview(m.ctx, m.paths.relay, gitrelay.HostGit(), true, os.Stderr) }); err != nil {
				return err
			}
		}
		if err = fault.Do("portal-removal", func() error {
			if err := m.ctx.Err(); err != nil {
				return err
			}
			return resources.RemovePortal(m.paths.portal)
		}); err != nil {
			return err
		}
		if err = fault.Do("state-removal", func() error {
			if err := m.ctx.Err(); err != nil {
				return err
			}
			return m.removeState()
		}); err != nil {
			return err
		}
		fmt.Println("✅ Done")
		return nil
	}
	if !keep {
		if err = resources.RemoveHomeRecord(m.ctx, m.paths.dir); err != nil {
			return err
		}
	}
	if len(present) == 0 {
		exists, err := resources.SSHExists(m.paths.dir)
		if err != nil {
			return err
		}
		if !exists {
			fmt.Printf("No jailbox resources to %s.\n", action)
			return nil
		}
	}
	if err = resources.RemoveSSH(m.ctx, m.paths.dir); err != nil {
		return err
	}
	if len(present) == 0 {
		fmt.Println("🧹 Removed orphaned SSH credentials.")
	} else if action == "reset" {
		fmt.Println("✅ Reset complete")
	} else {
		fmt.Println("✅ Stopped")
	}
	return nil
}

// Leave the identity in place until every other project file has gone.
func (m *machine) removeState() error {
	if err := resources.CheckPath(m.ctx, m.paths.dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(m.paths.dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() == projectidentity.File {
			continue
		}
		if err := os.RemoveAll(m.paths.dir + "/" + entry.Name()); err != nil {
			return err
		}
	}
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if err := os.RemoveAll(m.paths.dir + "/" + projectidentity.File); err != nil {
		return err
	}
	return os.Remove(m.paths.dir)
}

// Package relayconfig synchronizes the sandbox clone's ordinary local Git
// configuration before a new sandbox is declared ready.
package relayconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/container/internal/imagegit"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

const managedKey = "jailbox.relayremote"

// Run uses the image Git. Relay sessions never have host-command wrappers.
func Run() error {
	data, err := os.ReadFile(filepath.Join("/run/jailbox-sshd", forwardproto.RelayRemotesFile))
	if err != nil {
		return errors.New("could not read sandbox relay remote names")
	}
	var encoded [][]byte
	if err := json.Unmarshal(data, &encoded); err != nil || encoded == nil {
		return errors.New("invalid sandbox relay remote names")
	}
	names := make([]string, 0, len(encoded))
	for _, name := range encoded {
		names = append(names, string(name))
	}
	git, err := imagegit.Path()
	if err != nil {
		return err
	}
	return syncConfig(git, forwardproto.Project, names, os.Stderr)
}

func validName(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, "\x00\r\n")
}

func relayURL(name string) string {
	return forwardproto.RelayURL(buildversion.Version, name)
}

// Stage edits with native Git, then publish the complete config at once.
// Launch runs this before forwarding, home setup or editors start, so a
// failed edit cannot leave half a remote list in a retained clone.
func syncConfig(git, project string, names []string, diagnostics io.Writer) (err error) {
	dir := filepath.Join(project, ".git")
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("sandbox clone needs a real .git directory")
	}
	config := filepath.Join(dir, "config")
	info, err := os.Lstat(config)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("sandbox clone needs a regular .git/config")
	}
	original, err := os.ReadFile(config)
	if err != nil {
		return fmt.Errorf("could not read sandbox .git/config: %w", err)
	}
	desired := make(map[string]bool, len(names))
	for _, name := range names {
		if !validName(name) || desired[name] {
			return errors.New("invalid or duplicate relay remote name")
		}
		if name == forwardproto.CheckRemote {
			return checkRemoteCollision()
		}
		desired[name] = true
	}
	names = append(append([]string(nil), names...), forwardproto.CheckRemote)
	desired[forwardproto.CheckRemote] = true
	file, err := os.CreateTemp(dir, ".jailbox-config-")
	if err != nil {
		return fmt.Errorf("could not prepare writable sandbox .git/config: %w", err)
	}
	staged := file.Name()
	defer func() {
		for _, path := range []string{staged, staged + ".lock"} {
			if cleanupErr := os.Remove(path); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
				err = errors.Join(err, fmt.Errorf("could not clean up staged sandbox Git configuration: %w", cleanupErr))
			}
		}
	}()
	if _, err := file.Write(original); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	run := func(args ...string) ([]byte, error) {
		cmd := imagegit.Command(git, append([]string{"config", "--file", staged, "--no-includes"}, args...)...)
		return cmd.Output()
	}
	edit := func(args ...string) error {
		if _, err := run(args...); err != nil {
			return fmt.Errorf("could not update sandbox Git relay configuration: %w", err)
		}
		return nil
	}
	settings, err := run("--null", "--list")
	if err != nil {
		return errors.New("could not parse sandbox .git/config")
	}
	sections := make(map[string]bool)
	hasMarker := false
	var localKeys, localCheck []string
	for entry := range strings.SplitSeq(strings.TrimSuffix(string(settings), "\x00"), "\x00") {
		key, _, _ := strings.Cut(entry, "\n")
		localKeys = append(localKeys, key)
		if strings.HasPrefix(key, checkRemotePrefix) {
			localCheck = append(localCheck, entry)
		}
		if key == managedKey {
			hasMarker = true
		}
		if strings.HasPrefix(key, "remote.") {
			if end := strings.LastIndexByte(key, '.'); end > len("remote.") {
				sections[key[len("remote."):end]] = true
			}
		}
	}
	checkManaged := false
	if hasMarker {
		old, err := run("--null", "--get-all", managedKey)
		if err != nil {
			return errors.New("could not read previous sandbox relay remote names")
		}
		for _, name := range strings.Split(strings.TrimSuffix(string(old), "\x00"), "\x00") {
			if !validName(name) {
				return errors.New("invalid previous sandbox relay remote name")
			}
			checkManaged = checkManaged || name == forwardproto.CheckRemote
			if !desired[name] && sections[name] {
				if err := edit("--remove-section", "remote."+name); err != nil {
					return err
				}
				delete(sections, name)
			}
		}
		if err := edit("--unset-all", managedKey); err != nil {
			return err
		}
	}
	currentGit := func(args ...string) ([]byte, error) {
		cmd := imagegit.Command(git, args...)
		cmd.Dir = project
		return cmd.Output()
	}
	if len(localCheck) != 0 {
		if !checkManaged || !isManagedCheckRemote(localCheck) {
			return checkRemoteCollision()
		}
		effective, err := effectiveCheckSettings(currentGit)
		if err != nil {
			return err
		}
		if !isManagedCheckRemote(effective) {
			return checkRemoteCollision()
		}
	} else {
		// Includes and user configuration can also define a sandbox remote.
		effective, err := currentGit("remote")
		if err != nil {
			return fmt.Errorf("could not list effective sandbox Git remotes: %w", err)
		}
		for _, name := range strings.Split(string(effective), "\n") {
			if name == forwardproto.CheckRemote {
				return checkRemoteCollision()
			}
		}
	}
	for _, name := range names {
		// Host-managed names are authoritative. Remove their old section,
		// including stale push URLs, without removing refs or branch tracking.
		if sections[name] {
			if err := edit("--remove-section", "remote."+name); err != nil {
				return err
			}
		}
		var remoteSettings [][2]string
		if name == forwardproto.CheckRemote {
			remoteSettings = checkRemoteSettings(relayURL(name))
		} else {
			remoteSettings = [][2]string{
				{"remote." + name + ".url", relayURL(name)},
				{"remote." + name + ".fetch", "+refs/heads/*:refs/remotes/" + name + "/*"},
			}
		}
		for _, pair := range remoteSettings {
			if err := edit("--add", pair[0], pair[1]); err != nil {
				return err
			}
		}
		if err := edit("--add", managedKey, name); err != nil {
			return err
		}
	}
	if err := edit("--replace-all", "protocol.ext.allow", "always"); err != nil {
		return err
	}
	if err := syncHooks(git, project, names, localKeys, run, edit, diagnostics); err != nil {
		return err
	}
	if err := os.Chmod(staged, info.Mode().Perm()); err != nil {
		return err
	}
	// Reject competing Git edits observed during preparation. The normal
	// launch precedes user access; this is not a concurrent-config API.
	if _, err := os.Lstat(config + ".lock"); !os.IsNotExist(err) {
		return errors.New("sandbox .git/config is locked; finish the Git operation or recover the clone")
	}
	current, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(current, original) {
		return errors.New("sandbox .git/config changed during relay preparation; retry launch")
	}
	if err := os.Rename(staged, config); err != nil {
		return fmt.Errorf("could not publish writable sandbox .git/config: %w", err)
	}
	// New remote URLs can activate includes. Resolve the check destination
	// in the real repository before launch makes the sandbox available.
	return verifyCheckRemote(currentGit)
}

func checkRemoteCollision() error {
	return errors.New("a sandbox Git remote already uses " + forwardproto.CheckRemote + "; rename it and retry")
}

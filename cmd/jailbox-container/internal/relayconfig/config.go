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

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/imagegit"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

const managedKey = "jailbox.relayremote"

func remoteNames() ([]string, error) {
	data, err := os.ReadFile(filepath.Join("/run/jailbox-sshd", forwardproto.RelayRemotesFile))
	if err != nil {
		return nil, errors.New("could not read sandbox relay remote names")
	}
	var encoded [][]byte
	if err := json.Unmarshal(data, &encoded); err != nil || encoded == nil {
		return nil, errors.New("invalid sandbox relay remote names")
	}
	names := make([]string, 0, len(encoded))
	for _, name := range encoded {
		names = append(names, string(name))
	}
	return names, nil
}

func Run() error {
	names, err := remoteNames()
	if err != nil {
		return err
	}
	git, err := imagegit.Path()
	if err != nil {
		return err
	}
	return syncConfig(git, forwardproto.Project, names)
}

func validName(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.ContainsAny(name, "\x00\r\n")
}

func relayURL(name string) string {
	return forwardproto.RelayURL(buildversion.Version, name)
}

type configFile struct {
	entries []string
	run     func(...string) ([]byte, error)
	edit    func(...string) error
}

// Publish each set of edits atomically, leaving the original intact on failure.
func updateConfig(git, project string, update func(configFile) error) (err error) {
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
	// A repeat launch can find all hooks already in sync. Read the
	// snapshot through stdin so a check alone never writes to .git.
	var staged string
	defer func() {
		if staged == "" {
			return
		}
		for _, path := range []string{staged, staged + ".lock"} {
			if cleanupErr := os.Remove(path); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
				err = errors.Join(err, fmt.Errorf("could not clean up staged sandbox Git configuration: %w", cleanupErr))
			}
		}
	}()
	run := func(args ...string) ([]byte, error) {
		path := staged
		if path == "" {
			path = "-"
		}
		cmd := imagegit.Command(git, append([]string{"config", "--file", path, "--no-includes"}, args...)...)
		if staged == "" {
			cmd.Stdin = bytes.NewReader(original)
		}
		// Git can read the home configuration during startup even with
		// --file. Only the SSH observation needs the developer's settings.
		cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+os.DevNull)
		return cmd.Output()
	}
	edit := func(args ...string) error {
		if staged == "" {
			file, err := os.CreateTemp(dir, ".jailbox-config-")
			if err != nil {
				return fmt.Errorf("could not prepare writable sandbox .git/config: %w", err)
			}
			staged = file.Name()
			if _, err := file.Write(original); err != nil {
				file.Close()
				return err
			}
			if err := file.Close(); err != nil {
				return err
			}
		}
		if _, err := run(args...); err != nil {
			return fmt.Errorf("could not update sandbox Git relay configuration: %w", err)
		}
		return nil
	}
	settings, err := run("--null", "--list")
	if err != nil {
		return errors.New("could not parse sandbox .git/config")
	}
	entries := strings.Split(strings.TrimSuffix(string(settings), "\x00"), "\x00")
	if err := update(configFile{entries, run, edit}); err != nil || staged == "" {
		return err
	}
	data, err := os.ReadFile(staged)
	if err != nil || bytes.Equal(data, original) {
		return err
	}
	if err := os.Chmod(staged, info.Mode().Perm()); err != nil {
		return err
	}
	// A running sandbox may have another Git writer. Hold Git's lock
	// between comparing the original and publishing the staged changes.
	lock := config + ".lock"
	f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("sandbox .git/config is locked or unavailable; finish the Git operation or recover the clone: %w", err)
	}
	defer func() {
		if cleanupErr := os.Remove(lock); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("could not release sandbox Git configuration lock: %w", cleanupErr))
		}
	}()
	if err := f.Close(); err != nil {
		return err
	}
	current, err := os.ReadFile(config)
	if err != nil || !bytes.Equal(current, original) {
		return errors.New("sandbox .git/config changed during relay preparation; retry launch")
	}
	if err := os.Rename(staged, config); err != nil {
		return fmt.Errorf("could not publish writable sandbox .git/config: %w", err)
	}
	return nil
}

func syncConfig(git, project string, names []string) error {
	desired := make(map[string]bool, len(names))
	for _, name := range names {
		if !validName(name) || desired[name] {
			return errors.New("invalid or duplicate relay remote name")
		}
		if name == forwardproto.CheckRemote {
			return fmt.Errorf("host remote inventory uses reserved name %s", name)
		}
		desired[name] = true
	}
	names = append(append([]string(nil), names...), forwardproto.CheckRemote)
	desired[forwardproto.CheckRemote] = true
	return updateConfig(git, project, func(file configFile) error {
		if err := file.syncRemotes(names, desired); err != nil {
			return err
		}
		// Retained hooks may invoke an older helper version. Remove owned
		// hooks now, even if the later SSH check never reaches installation.
		return file.syncHooks(false, nil, io.Discard)
	})
}

func (file configFile) syncRemotes(names []string, desired map[string]bool) error {
	run, edit := file.run, file.edit
	sections := make(map[string]bool)
	hasMarker := false
	var localCheck []string
	for _, entry := range file.entries {
		key, _, _ := strings.Cut(entry, "\n")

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
	if len(localCheck) != 0 && (!checkManaged || !isManagedCheckRemote(localCheck)) {
		return ErrCheckRemoteCollision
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
	return edit("--replace-all", "protocol.ext.allow", "always")
}

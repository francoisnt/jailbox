package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/tailscale/hujson"
)

func updateSettings(original []byte, config string, fresh bool) ([]byte, error) {
	if !utf8.ValidString(config) || control.MatchString(config) || !utf8.Valid(original) {
		return nil, errors.New("editor settings require valid UTF-8 and a control-free SSH path")
	}
	if original == nil {
		original = []byte("{}\n")
	}
	tree, err := hujson.Parse(original)
	if err != nil {
		return nil, err
	}
	obj, ok := tree.Value.(*hujson.Object)
	if !ok {
		return nil, errors.New("settings.json must contain an object")
	}
	type setting struct {
		name  string
		value hujson.Literal
	}
	wanted := []setting{{"remote.SSH.configFile", hujson.String(config)}, {"remote.SSH.enableAgentForwarding", hujson.Bool(false)}}
	if fresh {
		wanted = append(wanted, setting{"remote.autoForwardPorts", hujson.Bool(false)}, setting{"files.readonlyFromPermissions", hujson.Bool(true)})
	}
	for _, s := range wanted {
		var found bool
		for i, m := range obj.Members {
			if m.Name.Value.(hujson.Literal).String() != s.name {
				continue
			}
			if found {
				return nil, fmt.Errorf("duplicate editor setting %q", s.name)
			}
			found = true
			if lit, ok := m.Value.Value.(hujson.Literal); !ok || lit.Kind() != s.value.Kind() || lit.String() != s.value.String() {
				obj.Members[i].Value.Value = s.value
			}
		}
		if !found {
			member := hujson.ObjectMember{
				Name:  hujson.Value{BeforeExtra: hujson.Extra("\n  "), Value: hujson.String(s.name)},
				Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: s.value},
			}
			if n := len(obj.Members); n > 0 && obj.Members[n-1].Value.AfterExtra != nil {
				member.Value.AfterExtra = hujson.Extra{}
			}
			obj.Members = append(obj.Members, member)
			if len(obj.AfterExtra) == 0 {
				obj.AfterExtra = hujson.Extra("\n")
			}
		}
	}
	return tree.Pack(), nil
}

func readSettings(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("settings.json must be a regular file")
	}
	return os.ReadFile(path)
}

func writeSettings(profile, config string) error {
	dir := filepath.Join(profile, "User")
	path := filepath.Join(dir, "settings.json")
	_, err := os.Lstat(profile)
	fresh := os.IsNotExist(err)
	for _, d := range []string{filepath.Dir(profile), profile, dir} {
		info, err := os.Lstat(d)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.IsDir() {
			return errors.New("invalid editor profile directory")
		}
	}
	old, err := readSettings(path)
	if err != nil {
		return err
	}
	data, err := updateSettings(old, config, fresh)
	if err != nil {
		return err
	}
	if bytes.Equal(old, data) {
		return nil
	}
	// Publish a new profile together with its defaults. An existing profile
	// without settings.json means the developer may have deleted the file.
	if fresh {
		parent := filepath.Dir(profile)
		if err := os.MkdirAll(parent, 0700); err != nil {
			return err
		}
		stage, err := os.MkdirTemp(parent, ".profile-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		if err := os.Mkdir(filepath.Join(stage, "User"), 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(stage, "User", "settings.json"), data, 0600); err != nil {
			return err
		}
		return os.Rename(stage, profile)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	return publishSettings(path, old, data)
}

func publishSettings(path string, old, data []byte) (result error) {
	f, err := os.CreateTemp(filepath.Dir(path), "settings.json.tmp.*")
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(f.Name()); err != nil && !os.IsNotExist(err) {
			result = errors.Join(result, err)
		}
	}()
	_, err = f.Write(data)
	if err = errors.Join(err, f.Chmod(0600), f.Close()); err != nil {
		return err
	}
	if old == nil {
		return os.Link(f.Name(), path)
	}
	current, err := readSettings(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current, old) {
		return errors.New("settings.json changed during update. Retry after saving your changes")
	}
	return os.Rename(f.Name(), path)
}

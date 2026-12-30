// Package mounts reads Linux mount flags in the process being checked.
package mounts

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

type mount struct {
	options, kind      string
	private, duplicate bool
}
type Table map[string]mount

func Read(root fs.FS) (Table, error) {
	data, err := fs.ReadFile(root, "proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	return Parse(string(data))
}

var unescape = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, "\\")

func Parse(data string) (Table, error) {
	table := Table{}
	for line := range strings.SplitSeq(strings.TrimSuffix(data, "\n"), "\n") {
		// Kernel fields are separated by ASCII spaces. Other bytes in a path
		// (including non-UTF8 bytes) must survive the comparison unchanged.
		f := strings.Split(line, " ")
		if len(f) < 10 {
			return nil, errors.New("invalid mount record")
		}
		sep := slices.Index(f[6:], "-") + 6
		if sep < 6 || sep+3 >= len(f) {
			return nil, errors.New("invalid mount fields")
		}
		path := unescape.Replace(f[4])
		_, duplicate := table[path]
		m := mount{options: f[5], kind: f[sep+1], private: true, duplicate: duplicate}
		for _, opt := range f[6:sep] {
			if strings.HasPrefix(opt, "shared:") || strings.HasPrefix(opt, "master:") || strings.HasPrefix(opt, "propagate_from:") {
				m.private = false
			}
		}
		table[path] = m
	}
	return table, nil
}

func (t Table) Mode(path, mode string) bool {
	m, ok := t[path]
	return ok && !m.duplicate && slices.Contains(strings.Split(m.options, ","), mode)
}

func (t Table) Mask(path, kind string) bool {
	m, ok := t[path]
	if !ok || m.duplicate || !m.private {
		return false
	}
	for child := range t {
		if strings.HasPrefix(child, path+"/") {
			return false
		}
	}
	return kind == "file" || kind == "directory" && m.kind == "tmpfs" && t.Mode(path, "ro")
}

func (t Table) Immutable(path string) error {
	m, ok := t[path]
	if !ok {
		return fmt.Errorf("authentication material is not a mount point: %s", path)
	}
	if m.duplicate {
		return fmt.Errorf("cannot determine authentication mount flags: %s", path)
	}
	if !t.Mode(path, "ro") {
		return fmt.Errorf("authentication mount is writable (%s): %s", m.options, path)
	}
	for child := range t {
		if strings.HasPrefix(child, path+"/") && !t.Mode(child, "ro") {
			return fmt.Errorf("writable mount inside authentication material: %s", child)
		}
	}
	return nil
}

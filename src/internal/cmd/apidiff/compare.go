package main

import (
	"fmt"
	"maps"
	"slices"

	"github.com/francoisnt/jailbox/internal/configapi"
)

type changes struct {
	lines          []string
	breakingChange bool
}

func (c changes) level() string {
	if c.breakingChange {
		return "breaking"
	}
	if len(c.lines) > 0 {
		return "added"
	}
	return "unchanged"
}

func (c *changes) breaking(format string, args ...any) {
	c.breakingChange = true
	c.lines = append(c.lines, "- **Breaking** — "+fmt.Sprintf(format, args...))
}

func (c *changes) added(name string) {
	c.lines = append(c.lines, "- Added `"+name+"`")
}

// Membership is per executable. Help, defaults and lifecycle ownership
// describe existing names without changing how they are invoked.
func members(s configapi.Surface) map[string]string {
	m := map[string]string{}
	for _, k := range s.Keys {
		m[k.Name] = k.Namespace + " " + k.Type
	}
	for program, commands := range map[string][]configapi.Command{"jailbox": s.Jailbox, "jailcore": s.Jailcore} {
		for _, cmd := range commands {
			m[program+" "+cmd.Name] = ""
		}
	}
	for _, r := range s.Results {
		m["review-apply "+r] = ""
	}
	return m
}

func compare(old, new configapi.Surface) changes {
	var c changes
	before, after := members(old), members(new)
	if old.Schema == 0 {
		// A move can leave a file-driven command under its old name.
		for _, cmd := range old.Jailbox {
			name := cmd.Name
			if _, moved := after["jailcore "+name]; !moved {
				continue
			}
			detail := ""
			switch name {
			case "--clean":
				detail = ". Unattended cleanup deletes the sandbox clone and home without prompting. Save your work first."
			case "validate", "exec", "shell":
				detail = ". Use jailcore to keep reading configuration from the environment."
			default:
				if _, retained := after["jailbox "+name]; retained {
					continue
				}
			}
			c.breaking("for automation replace `jailbox %s` with `jailcore %s`%s", name, name, detail)
			delete(before, "jailbox "+name)
			delete(after, "jailbox "+name)
		}
		for _, result := range new.Results {
			delete(after, "review-apply "+result)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if kind, ok := after[name]; !ok {
			c.breaking("removed `%s`", name)
		} else if before[name] != kind {
			c.breaking("changed `%s` from %s to %s", name, before[name], kind)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(after)) {
		if _, ok := before[name]; !ok {
			c.added(name)
		}
	}
	if old.Schema != 0 {
		for _, name := range slices.Sorted(maps.Keys(new.Outputs)) {
			if _, ok := old.Outputs[name]; !ok {
				c.added(name + " output")
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(old.Outputs)) {
		c.fields(name, old.Outputs[name], new.Outputs[name])
	}
	return c
}

func (c *changes) fields(name string, old, new configapi.Output) {
	positions := map[string]int{}
	for i, f := range old.Fields {
		positions[f.Name] = i + 1
	}
	last := 0
	for i, f := range new.Fields {
		pos := positions[f.Name]
		label := name + "." + f.Name
		if pos == 0 {
			trailing := i >= len(old.Fields) && slices.Equal(old.Fields, new.Fields[:len(old.Fields)])
			if old.Ignore == configapi.Optional || old.Ignore == configapi.Trailing && trailing {
				c.added(label)
			} else {
				c.breaking("added `%s` where readers expect a fixed layout", label)
			}
			continue
		}
		if pos < last {
			c.breaking("reordered `%s`", label)
		}
		last = max(last, pos)
		if prev := old.Fields[pos-1]; prev.Type != f.Type {
			c.breaking("changed `%s` from `%s` to `%s`", label, prev.Type, f.Type)
		}
		delete(positions, f.Name)
	}
	for _, field := range slices.Sorted(maps.Keys(positions)) {
		c.breaking("removed `%s.%s`", name, field)
	}
}

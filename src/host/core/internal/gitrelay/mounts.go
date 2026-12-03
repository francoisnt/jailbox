package gitrelay

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
)

// cloneMountPlan carries resolved filesystem policy, not publication rules.
// The private receipt keeps its existing root/ro/rw format.
type cloneMountPlan struct {
	rootWritable bool
	readonly     []string
	writable     []string
	hidden       []string
	explicit     []string
	lanes        []string
}

func readCloneMountReceipt(input io.Reader) (cloneMountPlan, error) {
	var plan cloneMountPlan
	rootSeen := false
	scanner := bufio.NewScanner(input)
	for scanner.Scan() {
		kind, path, ok := strings.Cut(scanner.Text(), "\t")
		if !ok {
			return plan, errors.New("invalid clone mount record")
		}
		if kind == "root" {
			if rootSeen || (path != "true" && path != "false") {
				return plan, errors.New("invalid clone mount root")
			}
			rootSeen, plan.rootWritable = true, path == "true"
			continue
		}
		if !pathpolicy.ValidMountPath(path) {
			return plan, errors.New("invalid clone mount pathname")
		}
		switch kind {
		case "ro":
			plan.readonly = append(plan.readonly, path)
		case "rw":
			plan.writable = append(plan.writable, path)
		default:
			return plan, errors.New("invalid clone mount record kind")
		}
	}
	if err := scanner.Err(); err != nil {
		return plan, err
	}
	if !rootSeen {
		return plan, errors.New("missing clone mount root")
	}
	return plan, nil
}

func (plan cloneMountPlan) receipt() []byte {
	var out bytes.Buffer
	fmt.Fprintf(&out, "root\t%t\n", plan.rootWritable)
	for _, path := range plan.readonly {
		fmt.Fprintf(&out, "ro\t%s\n", path)
	}
	for _, path := range plan.writable {
		fmt.Fprintf(&out, "rw\t%s\n", path)
	}
	return out.Bytes()
}

type mountKind int

const (
	mountMissing mountKind = iota
	mountFile
	mountDirectory
	// A regular file in a parent position establishes absence, but prevents
	// creating a missing directory without replacing the checkout's file.
	mountBelowFile
)

func (kind mountKind) absent() bool {
	return kind == mountMissing || kind == mountBelowFile
}

const (
	ordinaryMountRecovery = "run 'jailbox stop' then 'jailbox maintain' to repair the clone"
	cloneRecovery         = "repair the retained clone from the host; as a last resort, 'jailbox --clean' deletes the clone including unpublished work"
)

// Inspect each component without following links. The filesystem operations
// are additionally confined to the opened root. Like the Bash launch path,
// preparation assumes there is no concurrent sandbox writer.
func inspectMountPath(root *os.Root, path string) (mountKind, error) {
	if !pathpolicy.ValidMountPath(path) {
		return mountMissing, errors.New("invalid mount path")
	}
	paths := strings.Split(path, "/")
	for i := range paths {
		name := strings.Join(paths[:i+1], "/")
		info, err := root.Lstat(name)
		if os.IsNotExist(err) {
			return mountMissing, nil
		}
		if err != nil {
			return mountMissing, err
		}
		if info.IsDir() {
			if i == len(paths)-1 {
				return mountDirectory, nil
			}
			continue
		}
		if info.Mode().IsRegular() {
			if i == len(paths)-1 {
				return mountFile, nil
			}
			return mountBelowFile, nil
		}
		return mountMissing, errors.New("unsafe mount path component")
	}
	return mountMissing, errors.New("invalid mount path")
}

func ensureMountPoint(root *os.Root, path string, wanted mountKind) error {
	parts := strings.Split(path, "/")
	for i := range parts {
		name := strings.Join(parts[:i+1], "/")
		kind, err := inspectMountPath(root, name)
		if err != nil {
			return err
		}
		expected := mountDirectory
		if i == len(parts)-1 {
			expected = wanted
		}
		switch {
		case kind == expected:
		case kind != mountMissing:
			return errors.New("mount point has a different file type")
		case expected == mountDirectory:
			if err := root.Mkdir(name, 0777); err != nil {
				return err
			}
		case expected == mountFile:
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
			if err != nil {
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		default:
			return errors.New("invalid mount point type")
		}
	}
	return nil
}

func openCloneMountRoot(path string) (*os.Root, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("missing or unsafe sandbox clone mount root; %s", cloneRecovery)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, fmt.Errorf("could not open sandbox clone mount root: %w; %s", err, cloneRecovery)
	}
	return root, nil
}

func (plan cloneMountPlan) filter(clone *os.Root) (cloneMountPlan, error) {
	filtered := plan
	for _, group := range []struct {
		paths []string
		dest  *[]string
	}{{plan.readonly, &filtered.readonly}, {plan.writable, &filtered.writable}} {
		*group.dest = nil
		for _, path := range group.paths {
			kind, err := inspectMountPath(clone, path)
			if err != nil {
				return plan, fmt.Errorf("unsafe sandbox clone mount source %q: %w; %s", path, err, ordinaryMountRecovery)
			}
			if !kind.absent() {
				*group.dest = append(*group.dest, path)
			}
		}
	}
	return filtered, nil
}

func (plan cloneMountPlan) prepare(host, clone *os.Root, diagnostics io.Writer) (cloneMountPlan, error) {
	if kind, err := inspectMountPath(clone, ".git"); err != nil || kind != mountDirectory {
		return plan, fmt.Errorf("the sandbox Git clone has missing or invalid metadata; %s", cloneRecovery)
	}
	// Validate actual candidates before creating any missing mount points.
	if _, err := plan.filter(clone); err != nil {
		return plan, err
	}
	for _, path := range plan.explicit {
		hostKind, hostErr := inspectMountPath(host, path)
		if hostErr != nil || hostKind != mountMissing {
			continue
		}
		if kind, err := inspectMountPath(clone, path); err == nil && kind.absent() {
			fmt.Fprintf(diagnostics, "Warning: declared path '%s' is absent from both checkouts.\n", path)
		}
	}
	for _, path := range plan.writable {
		kind, err := inspectMountPath(clone, path)
		if err != nil {
			return plan, fmt.Errorf("unsafe sandbox clone mount source %q: %w; %s", path, err, ordinaryMountRecovery)
		}
		if kind != mountMissing || !slices.Contains(plan.lanes, path) {
			continue
		}
		hostKind, err := inspectMountPath(host, path)
		if err != nil {
			return plan, fmt.Errorf("unsafe host writable lane %q: %w; correct the host path before retrying", path, err)
		}
		if hostKind == mountBelowFile {
			return plan, fmt.Errorf("unsafe host writable lane %q: a parent is not a directory; correct the host path before retrying", path)
		}
		if hostKind == mountDirectory {
			if err := ensureMountPoint(clone, path, hostKind); err != nil {
				return plan, fmt.Errorf("could not prepare writable lane %q: %w; %s", path, err, ordinaryMountRecovery)
			}
		}
	}
	// Hidden mask points retain their existing preparation until plan 10.5.
	for _, path := range plan.hidden {
		kind, err := inspectMountPath(host, path)
		if err != nil || kind.absent() {
			return plan, fmt.Errorf("missing or unsafe hidden host path %q; correct the host path before retrying", path)
		}
		if err := ensureMountPoint(clone, path, kind); err != nil {
			return plan, fmt.Errorf("could not prepare hidden path %q: %w; %s", path, err, cloneRecovery)
		}
	}
	return plan.filter(clone)
}

func (plan cloneMountPlan) restore(generation string) (cloneMountPlan, error) {
	name := filepath.Join(generation, "project-mounts")
	info, err := os.Lstat(name)
	if err != nil || info.Mode() != 0600 {
		return plan, errors.New("invalid clone mount inventory")
	}
	data, err := readPrivateFile(name, int64(len(plan.receipt())))
	if err != nil {
		return plan, err
	}
	if len(data) == 0 || data[len(data)-1] != '\n' || bytes.ContainsAny(data, "\r") {
		return plan, errors.New("invalid clone mount inventory")
	}
	recorded, err := readCloneMountReceipt(bytes.NewReader(data))
	if err != nil || recorded.rootWritable != plan.rootWritable {
		return plan, errors.New("invalid clone mount inventory")
	}
	for _, group := range []struct{ recorded, allowed []string }{
		{recorded.readonly, plan.readonly}, {recorded.writable, plan.writable},
	} {
		seen := make(map[string]bool)
		for _, path := range group.recorded {
			if seen[path] || !slices.Contains(group.allowed, path) {
				return plan, errors.New("invalid clone mount inventory")
			}
			seen[path] = true
		}
	}
	plan.readonly, plan.writable = recorded.readonly, recorded.writable
	return plan, nil
}

func (plan cloneMountPlan) validateRecorded(clone *os.Root) error {
	for _, paths := range [][]string{plan.readonly, plan.writable, plan.hidden} {
		for _, path := range paths {
			if kind, err := inspectMountPath(clone, path); err != nil || kind.absent() {
				return fmt.Errorf("unsafe or missing recorded sandbox clone mount source %q; stop and relaunch", path)
			}
		}
	}
	return nil
}

// ResolveCloneMounts owns preparation and the private receipt, returning
// only the actual mounts. Attachment reads the receipt without inspecting
// unrelated clone paths; restart additionally validates recorded sources.
func ResolveCloneMounts(action, project, clonePath, generation, mode string, input io.Reader, output, diagnostics io.Writer) error {
	declarations, err := pathpolicy.ReadPolicy(input)
	if err != nil {
		return err
	}
	resolved, err := pathpolicy.Resolve(declarations.PathPolicy, true, mode)
	if err != nil {
		return err
	}
	plan := cloneMountPlan{rootWritable: resolved.MountRootWritable, explicit: declarations.ExplicitPaths, lanes: declarations.Writable}
	for _, rule := range resolved.Mounts {
		switch rule.Class {
		case pathpolicy.ReadOnly:
			plan.readonly = append(plan.readonly, rule.Path)
		case pathpolicy.Writable:
			plan.writable = append(plan.writable, rule.Path)
		case pathpolicy.Hidden:
			plan.hidden = append(plan.hidden, rule.Path)
		default:
			return errors.New("invalid clone mount class")
		}
	}
	for _, paths := range [][]string{plan.readonly, plan.writable, plan.hidden, plan.explicit, plan.lanes} {
		for _, path := range paths {
			if !pathpolicy.ValidMountPath(path) {
				return errors.New("invalid clone mount pathname")
			}
		}
	}
	if action == "restore" || action == "resume" {
		plan, err = plan.restore(generation)
		if err != nil {
			return err
		}
	}
	if action != "restore" {
		clone, err := openCloneMountRoot(clonePath)
		if err != nil {
			return err
		}
		defer clone.Close()
		switch action {
		case "prepare":
			host, err := os.OpenRoot(project)
			if err != nil {
				return err
			}
			defer host.Close()
			plan, err = plan.prepare(host, clone, diagnostics)
			if err != nil {
				return err
			}
		case "save":
			plan, err = plan.filter(clone)
			if err != nil {
				return err
			}
			// Masks are still actual runtime path restrictions in 10.4.
			if err := plan.validateRecorded(clone); err != nil {
				return err
			}
			if err := writePrivateFile(generation, "project-mounts", plan.receipt(), 0600); err != nil {
				return err
			}
		case "resume":
			if err := plan.validateRecorded(clone); err != nil {
				return err
			}
		default:
			return errors.New("invalid clone mount operation")
		}
	}
	_, err = output.Write(plan.receipt())
	return err
}

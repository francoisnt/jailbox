package configuration

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"golang.org/x/sys/unix"
)

func physicalTemp(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestIdentity(t *testing.T) {
	for path, want := range map[string]string{
		"/!!!":                                   "1f92cc380b48\tjailbox-1f92cc380b48",
		"/projects/plain":                        "043e05b0713a\tjailbox-plain-043e05b0713a",
		"/projects/with spaces":                  "372a956dfced\tjailbox-with-spaces-372a956dfced",
		"/projects/équipe-日本語":                   "087ccf322362\tjailbox-quipe-087ccf322362",
		"/projects/ABC-__a-01234567890123456789": "c09eecfff23d\tjailbox-abc-a-0123456789012345-c09eecfff23d",
	} {
		id := hostinputs.ProjectID(path)
		if got := id + "\t" + resourcePrefix(path, id); got != want {
			t.Errorf("%s: %q", path, got)
		}
	}
}

func TestBoundary(t *testing.T) {
	base := physicalTemp(t)
	project, home := base+"/project", base+"/project-home"
	for _, dir := range []string{project, home, home + "/child"} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := boundary(project, home, base+"/project-state/missing"); err != nil {
		t.Fatal(err)
	}
	if err := boundary(home+"/child", home, home+"/state"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(project+"/missing", base+"/state"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][3]string{{base, home, "/"}, {project, home, base + "/state/jailbox"}, {project, home, project + "/../project/x"}, {project, base + "/missing", "/"}, {project, "", "/"}, {project, home, "/bad\n"}} {
		if err := boundary(args[0], args[1], args[2]); err == nil {
			t.Error(args)
		}
	}
}

var pathKeys = []string{"READONLY_PATHS", "WRITABLE_PATHS", "HIDDEN_PATHS", "PROTECTION_ANCHORS", "REVIEW_REQUIRED_PATHS"}

func TestProjectPaths(t *testing.T) {
	base := physicalTemp(t)
	project := base + "/root"
	if err := os.MkdirAll(project+"/dir", 0700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, project+"/file", "data")
	if err := unix.Mkfifo(project+"/fifo", 0600); err != nil {
		t.Fatal(err)
	}
	for link, dest := range map[string]string{base + "/alias": project, project + "/link": "dir", project + "/escape": base, project + "/broken": "missing"} {
		if err := os.Symlink(dest, link); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range pathKeys {
		for _, path := range []string{"", "/tmp", ".", "..", "./dir", "dir/../file", "dir/", "dir//x", "dir:x"} {
			if _, err := Load([]string{"JAILBOX_CONFIG_" + key + "_0=" + path}); err == nil {
				t.Error(key, path)
			}
		}
		for _, relay := range []bool{false, true} {
			for _, path := range []string{"file", "dir", "missing", "dir/missing", "file/missing", "fifo", "link", "link/missing", "escape/root", "broken"} {
				c := load(t, key+"_0="+path)
				result, err := c.Resolve(base+"/alias", "initialize", "", relay)
				want := path == "file" || path == "dir" || relay && (path == "missing" || path == "dir/missing")
				if (err == nil) != want || err != nil && !reflect.DeepEqual(result, Policy{}) {
					t.Errorf("%s %s relay=%t: %+v %v", key, path, relay, result, err)
				}
			}
		}
		c := load(t, key+"_0=file", key+"_1=file")
		before := digest(t, c)
		result, err := c.Resolve(project, "initialize", "", false)
		if err != nil || len(result.Overlays)+len(result.Hidden) != 1 || digest(t, c) != before {
			t.Error(key, result, err)
		}
	}
}

func TestSetup(t *testing.T) {
	project := physicalTemp(t)
	c := load(t, "HOME_SETUP_SCRIPT=setup", "SETUP_INPUT_SCRIPT=provider")
	if _, err := c.Resolve(project, "mounted", "", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resolve(project, "bind", "", true); err == nil {
		t.Fatal("missing host setup")
	}
	for _, name := range []string{"setup", "provider"} {
		path := project + "/" + name
		writeFile(t, path, "no interpreter")
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Resolve(project, "bind", "", false); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"setup", "provider"} {
		if _, err := c.Resolve(project, "initialize", "", true); err == nil || !strings.Contains(err.Error(), "interpreter") {
			t.Fatal(name, err)
		}
		writeFile(t, project+"/"+name, "#!/bin/sh\n")
	}
	if _, err := c.Resolve(project, "initialize", "", true); err != nil {
		t.Fatal(err)
	}
	c.Arrays["HIDDEN_PATHS"] = []string{"provider"}
	if _, err := c.Resolve(project, "initialize", "", false); err == nil || !strings.Contains(err.Error(), "conflicts with HIDDEN_PATHS") {
		t.Fatal(err)
	}
}

func TestReviewAndAnchors(t *testing.T) {
	project := physicalTemp(t)
	anchor := load(t, "WRITABLE_PATHS_0=other", "PROTECTION_ANCHORS_0=locked")
	review := load(t, "WRITABLE_PATHS_0=other", "REVIEW_REQUIRED_PATHS_0=locked")
	if digest(t, anchor) == digest(t, review) {
		t.Fatal("anchor and review have identical configuration identity")
	}
	for _, row := range []struct {
		config Config
		want   pathpolicy.PathClass
	}{
		{anchor, pathpolicy.ReadOnly}, {review, pathpolicy.Review},
		{load(t, "PROTECTION_ANCHORS_0=locked", "WRITABLE_PATHS_0=locked/lane"), pathpolicy.Review},
		{load(t, "REVIEW_REQUIRED_PATHS_0=locked", "WRITABLE_PATHS_0=locked/lane"), pathpolicy.Writable},
	} {
		records, err := row.config.Resolve(project, "initialize", "", true)
		if err != nil {
			t.Fatal(err)
		}
		if records.Publication.Classifier().Classify("locked/lane/file") != row.want {
			t.Fatal(records)
		}
	}
}

func TestNestedMounts(t *testing.T) {
	project := physicalTemp(t)
	for _, path := range []string{"a/b/c", "ab"} {
		if err := os.MkdirAll(project+"/"+path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Inputs and expected surviving mounts, each in read-only, writable,
	// hidden order. A dash denotes an empty set.
	const grid = `a a - - - -
a a/b - - a/b -
a/b a - a/b a -
a - a - - a
a - a/b a - a/b
a/b - a - - a
- a a - - a
- a a/b - a a/b
- a/b a - - a
a a a - - a
a a/b a/b/c - a/b a/b/c
a a/b/c a/b - - a/b
a/b a a/b/c a/b a a/b/c
a/b/c a a/b - a a/b
a/b a/b/c a - - a
a/b/c a/b a - - a
a a a/b - - a/b
a/b a a - - a
a - ab a - ab`
	for line := range strings.SplitSeq(grid, "\n") {
		row := strings.Fields(line)
		var settings []string
		for i, key := range pathKeys[:3] {
			if row[i] != "-" {
				settings = append(settings, key+"_0="+row[i])
			}
		}
		result, err := load(t, settings...).Resolve(project, "initialize", "", false)
		if err != nil {
			t.Fatal(err)
		}
		for i, paths := range [][]string{result.ReadOnly, result.Write, result.Hidden} {
			want := row[i+3]
			if want == "-" {
				want = ""
			}
			if strings.Join(paths, ",") != want {
				t.Error(line, result)
			}
		}
	}
}

func TestMountRecheck(t *testing.T) {
	project := physicalTemp(t)
	if err := os.MkdirAll(project+"/policy/dir", 0700); err != nil {
		t.Fatal(err)
	}
	for link, dest := range map[string]string{"escape": physicalTemp(t), "cycle": "cycle", "broken": "missing", "local": "dir"} {
		if err := os.Symlink(dest, project+"/policy/"+link); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range pathKeys {
		c := load(t, key+"_0=policy")
		before, err := c.Resolve(project, "initialize", "", false)
		if err != nil || len(before.Overlays)+len(before.Hidden) != 1 {
			t.Fatal(key, before, err)
		}
		if err := os.Rename(project+"/policy", project+"/original"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("original", project+"/policy"); err != nil {
			t.Fatal(err)
		}
		if p, err := c.Resolve(project, "initialize", "", false); err == nil || !reflect.DeepEqual(p, Policy{}) {
			t.Fatal(key, p, err)
		}
		if err := os.Remove(project + "/policy"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(project+"/original", project+"/policy"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMountOrderAndMasks(t *testing.T) {
	project := physicalTemp(t)
	for _, dir := range []string{"a/b/c/d", "-option", "lane/hidden"} {
		if err := os.MkdirAll(project+"/"+dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"lane/hidden/Containerfile", "dir,comma", "-option/*[literal]"} {
		writeFile(t, project+"/"+file, "")
	}
	input := project + "/lane/hidden/Containerfile"
	c := load(t, "READONLY_PATHS_0=a/b/c/d", "READONLY_PATHS_1=a/b", "READONLY_PATHS_2=a/b", "WRITABLE_PATHS_0=a/b/c", "WRITABLE_PATHS_1=a", "HIDDEN_PATHS_0=lane/hidden", "HIDDEN_PATHS_1=dir,comma", "HIDDEN_PATHS_2=-option/*[literal]")
	p, err := c.Resolve(project, "initialize", input, false)
	if err != nil || p.Writable || !slices.Equal(p.Overlays, []pathpolicy.Rule{{Class: pathpolicy.Writable, Path: "a"}, {Class: pathpolicy.ReadOnly, Path: "a/b"}, {Class: pathpolicy.Writable, Path: "a/b/c"}, {Class: pathpolicy.ReadOnly, Path: "a/b/c/d"}}) || strings.Join(p.Hidden, ":") != "-option/*[literal]:dir,comma:lane/hidden" {
		t.Fatal(p, err)
	}
	c = load(t, "HIDDEN_PATHS_0=lane", "WRITABLE_PATHS_0=lane/hidden", "READONLY_PATHS_0=lane/hidden/Containerfile")
	p, err = c.Resolve(project, "initialize", input, false)
	if err != nil || p.Writable || len(p.Overlays) != 0 || strings.Join(p.Hidden, ",") != "lane" {
		t.Fatal(p, err)
	}
	for _, key := range []string{"READONLY_PATHS", "WRITABLE_PATHS"} {
		c := load(t, "HIDDEN_PATHS_0=lane", key+"_0=lane/missing")
		if p, err := c.Resolve(project, "initialize", input, false); err == nil || !reflect.DeepEqual(p, Policy{}) {
			t.Fatal(p, err)
		}
	}
}

func TestAutomaticFileInWritableLane(t *testing.T) {
	project := physicalTemp(t)
	if err := os.MkdirAll(project+"/a/b/c/d", 0700); err != nil {
		t.Fatal(err)
	}
	input := project + "/a/b/Containerfile"
	writeFile(t, input, "FROM scratch")
	c := load(t, "READONLY_PATHS_0=a/b/c", "READONLY_PATHS_1=a", "WRITABLE_PATHS_0=a/b/c/d", "WRITABLE_PATHS_1=a/b", "WRITABLE_PATHS_2=a/b/Containerfile")
	for range 2 {
		p, err := c.Resolve(project, "initialize", input, false)
		if err != nil || p.Writable || !slices.Equal(p.Overlays, []pathpolicy.Rule{{Class: pathpolicy.Writable, Path: "a/b"}, {Class: pathpolicy.ReadOnly, Path: "a/b/Containerfile"}, {Class: pathpolicy.ReadOnly, Path: "a/b/c"}, {Class: pathpolicy.Writable, Path: "a/b/c/d"}}) {
			t.Fatal(p, err)
		}
		slices.Reverse(c.Arrays["READONLY_PATHS"])
		slices.Reverse(c.Arrays["WRITABLE_PATHS"])
	}
	c = load(t, "WRITABLE_PATHS_0=a/b/Containerfile")
	p, err := c.Resolve(project, "initialize", input, false)
	if err != nil || p.Writable || len(p.Overlays) != 0 {
		t.Fatal(p, err)
	}
}

func TestSelectedAnchors(t *testing.T) {
	project := physicalTemp(t)
	c := load(t, "WRITABLE_PATHS_0=open", "PROTECTION_ANCHORS_0=jailbox.conf", "PROTECTION_ANCHORS_1=selected.conf")
	want := pathpolicy.PathPolicy{Writable: []string{"open", ".git"}, Anchors: []string{"jailbox.conf", "selected.conf"}}
	for _, review := range []bool{false, true} {
		if review {
			c.Arrays["REVIEW_REQUIRED_PATHS"] = []string{"jailbox.conf", "selected.conf"}
			want.Review = []string{"jailbox.conf", "selected.conf"}
		}
		p, err := c.Resolve(project, "initialize", "", true)
		if err != nil || !p.Writable || len(p.Overlays) != 0 || !reflect.DeepEqual(p.Publication, want) {
			t.Fatal(p, err)
		}
	}
}

func TestBoundaryIdentity(t *testing.T) {
	base := physicalTemp(t)
	project := base + "/Project"
	if err := os.MkdirAll(project+"/home", 0700); err != nil {
		t.Fatal(err)
	}
	check := func(alias string) {
		t.Helper()
		if err := boundary(project, alias+"/home", base+"/state"); err == nil {
			t.Error("accepted HOME inside alias")
		}
		if err := boundary(project, base, alias+"/missing/state"); err == nil {
			t.Error("accepted state under alias")
		}
	}
	link := base + "/link"
	if err := os.Symlink(project, link); err != nil {
		t.Fatal(err)
	}
	check(link)
	lower := base + "/project"
	if err := os.Mkdir(lower, 0700); err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	first, err := os.Stat(project)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(lower)
	if err != nil {
		t.Fatal(err)
	}
	same := os.SameFile(first, second)
	t.Run("case alias", func(t *testing.T) {
		if !same {
			t.Skip("case variants are distinct on this filesystem")
		}
		check(lower)
	})
	t.Run("distinct case", func(t *testing.T) {
		if same {
			t.Skip("case variants name the same directory")
		}
		if err := boundary(project, lower, lower+"/new/state"); err != nil {
			t.Fatal(err)
		}
	})
	if err := os.Symlink("loop", base+"/loop"); err != nil {
		t.Fatal(err)
	}
	if _, err := hostinputs.ContainsPath(project, base+"/loop/missing", true); err == nil {
		t.Fatal("ignored ancestor inspection failure")
	}
	if err := boundary(project, base, base+"/loop/missing"); err == nil {
		t.Fatal("accepted unresolvable state")
	}
	t.Setenv("TMPDIR", project)
	if _, err := hostinputs.TemporaryRoot(base + "/missing"); err == nil {
		t.Fatal("used unverified temporary directory")
	}
}

package configuration

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/configapi"
)

func load(t *testing.T, settings ...string) Config {
	t.Helper()
	var env []string
	for _, s := range settings {
		env = append(env, "JAILBOX_CONFIG_"+s)
	}
	c, err := Load(env)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestEnvironment(t *testing.T) {
	const literal = "  $(false), **  "
	if got := load(t, "DEV_IMAGE="+literal, "READONLY_PATHS_1=a, b", "READONLY_PATHS_0= trailing "); got.Scalars["DEV_IMAGE"] != literal || !slices.Equal(got.Arrays["READONLY_PATHS"], []string{" trailing ", "a, b"}) {
		t.Fatal("altered environment values", got)
	}
	c := load(t, "DEV_IMAGE=img with spaces,commas=1", "CPU_LIMIT=0.5", "MEMORY_LIMIT=1.5g", "PIDS_LIMIT=1024", "GIT_RELAY_ALLOW=", "EGRESS_ALLOW_1=api.github.com", "EGRESS_ALLOW_0=github.com", "READONLY_PATHS_0=dir with space/file,comma")
	if c.Scalars["DEV_IMAGE"] != "img with spaces,commas=1" ||
		c.Scalars["MEMORY_LIMIT"] != "1.5g" ||
		c.Scalars["CPU_LIMIT"] != "0.5" ||
		c.Scalars["PIDS_LIMIT"] != "1024" ||
		len(c.Arrays["GIT_RELAY_ALLOW"]) != 0 ||
		!slices.Equal(c.Arrays["EGRESS_ALLOW"], []string{"github.com", "api.github.com"}) ||
		!slices.Equal(c.Arrays["READONLY_PATHS"], []string{"dir with space/file,comma"}) {
		t.Fatal(c)
	}
	if load(t, "MEMORY_LIMIT=").Scalars["MEMORY_LIMIT"] != "" {
		t.Fatal("lost explicit empty scalar")
	}
	var entries []string
	for i := 299; i >= 0; i-- {
		entries = append(entries, fmt.Sprintf("READONLY_PATHS_%d=file%d", i, i))
	}
	paths := load(t, entries...).Arrays["READONLY_PATHS"]
	if len(paths) != 300 || paths[299] != "file299" || paths[10] != "file10" {
		t.Fatal(paths)
	}
}

func TestRejections(t *testing.T) {
	for _, row := range []struct{ values, diagnostic string }{
		{"DEV_IMAGE=x\x01", "control character"},
		{"DEV_IMAGE=x\n", "control character"},
		{"READONLY_PATHS_0=\tx", "control character"},
		{"READONLY_PATHS_01=a", "malformed"},
		{"READONLY_PATHS_X=x", "malformed"},
		{"READONLY_PATHS_9999999999999999999999999=a", "READONLY_PATHS_0"},
		{"NOPE=", "unknown"},
		{"NOPE_0=value", "unknown"},
		{"bad=x", "unknown"},
		{"EDITOR=code", "unknown"},
		{"EGRESS_ALLOW=github.com", "non-empty bare"},
		{"EGRESS_ALLOW=|EGRESS_ALLOW_0=github.com", "mixes"},
		{"READONLY_PATHS_0=a|READONLY_PATHS_2=b", "READONLY_PATHS_1"},
		{"READONLY_PATHS_0=", "empty"},
		{"EGRESS_ALLOW_0=localhost", "invalid EGRESS_ALLOW"},
		{"EGRESS_ALLOW_0=*.org", "invalid EGRESS_ALLOW"},
		{"GIT_RELAY=on", "invalid GIT_RELAY"},
		{"GIT_RELAY_ALLOW_0=allow", "invalid GIT_RELAY_ALLOW"},
		{"GIT_RELAY_PROJECT_CONFIG=", "invalid GIT_RELAY_PROJECT_CONFIG"},
		{"SETUP_INPUT_SCRIPT=x", "requires HOME_SETUP_SCRIPT"},
		{"HOME_SETUP_SCRIPT=../x", "invalid HOME_SETUP_SCRIPT"},
		{"HOME_SETUP_SCRIPT=x|SETUP_INPUT_SCRIPT=./y", "invalid SETUP_INPUT_SCRIPT"},
		{"HIDDEN_PATHS_0=a|HIDDEN_PATHS_1=a/b", "overlapping"},
		{"HIDDEN_PATHS_0=a/b|HIDDEN_PATHS_1=a", "overlapping"},
	} {
		entries := strings.Split(row.values, "|")
		for i := range entries {
			entries[i] = "JAILBOX_CONFIG_" + entries[i]
		}
		_, err := Load(entries)
		name, _, _ := strings.Cut(entries[len(entries)-1], "=")
		wantName := strings.Contains(row.diagnostic, "READONLY_PATHS_") ||
			row.diagnostic == "control character" || row.diagnostic == "unknown"
		if err == nil || !strings.Contains(err.Error(), row.diagnostic) ||
			wantName && !strings.Contains(err.Error(), name) {
			t.Errorf("%q: %v", entries, err)
		}
	}
	for _, v := range []string{"", "TRUE", "False", "0", "1", "yes", "no", " true", "false "} {
		if _, err := Load([]string{"JAILBOX_CONFIG_EPHEMERAL_HOME=" + v}); err == nil || !strings.Contains(err.Error(), "invalid EPHEMERAL_HOME") {
			t.Errorf("accepted %q", v)
		}
	}
}

func TestDeclarations(t *testing.T) {
	scalars, arrays, defaults := configapi.ScalarKeys, configapi.ArrayKeys, configapi.Defaults
	defer func() {
		configapi.ScalarKeys, configapi.ArrayKeys, configapi.Defaults = scalars, arrays, defaults
		delete(arrayKinds, "FUTURE_PATHS")
	}()
	configapi.ScalarKeys = append(scalars, "FUTURE_LIMIT")
	configapi.Defaults = append(defaults, "FUTURE_LIMIT=fallback")
	for _, v := range []string{"fallback", "", "explicit"} {
		var env []string
		if v != "fallback" {
			env = []string{"FUTURE_LIMIT=" + v}
		}
		if c := load(t, env...); c.Scalars["FUTURE_LIMIT"] != v {
			t.Fatal(c)
		}
	}
	configapi.ArrayKeys = append(arrays, "FUTURE_PATHS")
	configapi.Defaults = append(configapi.Defaults, "FUTURE_PATHS=")
	if _, err := Load(nil); err == nil || !strings.Contains(err.Error(), "FUTURE_PATHS") {
		t.Fatal("accepted incomplete mapping", err)
	}
	arrayKinds["FUTURE_PATHS"] = "review"
	if _, err := Load([]string{"JAILBOX_CONFIG_FUTURE_PATHS_0=../outside"}); err == nil {
		t.Fatal("skipped lexical check")
	}
	c := load(t, "FUTURE_PATHS_0=first value", "FUTURE_PATHS_1=second")
	stream, err := c.stream("dev", false, "")
	if err != nil || !strings.Contains(stream, "array\tFUTURE_PATHS\t2\nvalue\tfirst value\nvalue\tsecond\n") {
		t.Fatal(stream, err)
	}
	configapi.ArrayKeys = arrays
	if _, err := Load(nil); err == nil {
		t.Fatal("accepted undeclared mapping")
	}
}

func digest(t *testing.T, c Config) string {
	t.Helper()
	d, err := c.Digest("1.2.3", false, "")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestDigest(t *testing.T) {
	c := load(t, "DEV_IMAGE=example.invalid/dev:tag", "EGRESS_ALLOW_0=b.example.com", "EGRESS_ALLOW_1=a.example.com", "EGRESS_ALLOW_2=b.example.com", "READONLY_PATHS_0=z", "READONLY_PATHS_1=a")
	const want = "85104f7e2953746c684332fc8b72717f533787e5798cdd64d31df306bfdb2cd1"
	if got := digest(t, c); got != want {
		t.Fatalf("canonical digest %s", got)
	}
	stream, err := c.stream("1.2.3", false, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, keys := range [][]string{configapi.ScalarKeys, configapi.ArrayKeys} {
		for _, key := range keys {
			if strings.Count(stream, "\t"+key+"\t") != 1 {
				t.Fatalf("wrong count for %s in %q", key, stream)
			}
		}
	}
	for _, v := range []string{"dev", "1.2.4"} {
		if got, err := c.Digest(v, false, ""); err != nil || got == want {
			t.Fatal("version not bound", got, err)
		}
	}
	if got, err := c.Digest("1.2.3", true, ""); err != nil || got == want {
		t.Fatal("relay activation not bound", got, err)
	}
	for _, v := range []string{"bad\tfield", "bad\nfield"} {
		if _, err := c.Digest(v, false, ""); err == nil {
			t.Fatal("accepted malformed version")
		}
		if _, err := c.Digest("dev", false, v); err == nil {
			t.Fatal("accepted malformed path")
		}
	}
	a := load(t, "DEV_IMAGE=img")
	b := load(t, "DEV_IMAGE=img", "CPU_LIMIT=2", "MEMORY_LIMIT=4g", "PIDS_LIMIT=256", "EGRESS_ALLOW=", "READONLY_PATHS=")
	if digest(t, a) != digest(t, b) || digest(t, a) == digest(t, load(t, "DEV_IMAGE=img", "MEMORY_LIMIT=8g")) {
		t.Fatal("wrong effective defaults")
	}
	for _, key := range configapi.ArrayKeys {
		first, second := "a.example", "b.example"
		if key == "GIT_RELAY_ALLOW" {
			first, second = "tags", "delete"
		}
		ordered := load(t, key+"_0="+first, key+"_1="+second)
		reversed := load(t, key+"_0="+second, key+"_1="+first)
		repeated := load(t, key+"_0="+first, key+"_1="+second, key+"_2="+first)
		set := key == "EGRESS_ALLOW" || key == "GIT_RELAY_ALLOW"
		if (digest(t, ordered) == digest(t, reversed)) != set || (digest(t, ordered) == digest(t, repeated)) != set || digest(t, ordered) == digest(t, load(t)) {
			t.Error(key)
		}
		if !slices.Equal(repeated.Arrays[key], []string{first, second, first}) {
			t.Fatal("digest mutated configuration")
		}
	}
}

func TestHomeRetention(t *testing.T) {
	for _, setup := range []string{"", "setup.sh"} {
		s := "HOME_SETUP_SCRIPT=" + setup
		omitted, persistent, ephemeral := load(t, s), load(t, s, "EPHEMERAL_HOME=false"), load(t, s, "EPHEMERAL_HOME=true")
		if omitted.Scalars["EPHEMERAL_HOME"] != "false" || digest(t, omitted) != digest(t, persistent) || digest(t, omitted) == digest(t, ephemeral) {
			t.Fatal("wrong retention or digest", setup)
		}
	}
}

func TestMissingContainerfile(t *testing.T) {
	root := physicalTemp(t)
	for _, parentIsFile := range []bool{false, true} {
		if parentIsFile {
			writeFile(t, filepath.Join(root, ".devcontainer"), "ordinary file")
		}
		for _, tc := range []struct{ configured, advice string }{
			{"", "Configure DEV_IMAGE or DEV_CONTAINERFILE"},
			{".devcontainer/Containerfile", "configured Containerfile does not exist: .devcontainer/Containerfile"},
		} {
			c := load(t, "DEV_CONTAINERFILE="+tc.configured)
			for _, mode := range []string{"launch", "build"} {
				if _, err := c.selectBuild(root, mode); err == nil || !strings.Contains(err.Error(), tc.advice) {
					t.Errorf("%s, parentIsFile=%t: want %q, got %v", mode, parentIsFile, tc.advice, err)
				}
			}
			s, err := c.selectBuild(root, "attach")
			if err != nil || s.path != "" {
				t.Errorf("attach %q, parentIsFile=%t: %v %v", tc.configured, parentIsFile, s, err)
			}
			if stream, err := c.stream("dev", false, s.path); err != nil || !strings.HasSuffix(stream, "containerfile\tmissing\n") {
				t.Fatal(stream, err)
			}
		}
	}
}

func TestContainerfileInspectionFailure(t *testing.T) {
	root := physicalTemp(t)
	// A lookup failure other than a missing path must also block attachment.
	if err := os.Symlink(".devcontainer", filepath.Join(root, ".devcontainer")); err != nil {
		t.Fatal(err)
	}
	c := load(t)
	for _, mode := range []string{"launch", "build", "attach"} {
		if _, err := c.selectBuild(root, mode); err == nil || !strings.Contains(err.Error(), "cannot inspect Containerfile") {
			t.Errorf("%s: expected inspection failure, got %v", mode, err)
		}
	}
}

func TestBuildSelection(t *testing.T) {
	root := physicalTemp(t)
	c := load(t)
	explicit := load(t, "DEV_CONTAINERFILE=Containerfile")
	path := filepath.Join(root, "Containerfile")
	writeFile(t, path, "FROM scratch")
	a, err := c.selectBuild(root, "launch")
	if err != nil || a.path != path {
		t.Fatal(a, err)
	}
	b, err := explicit.selectBuild(root, "attach")
	if err != nil || b.path != path {
		t.Fatal(b, err)
	}
	before, _ := c.Digest("dev", false, path)
	if d, _ := explicit.Digest("dev", false, path); d == before {
		t.Fatal("lost configured spelling")
	}
	writeFile(t, path, "FROM alpine")
	if d, _ := c.Digest("dev", false, path); d != before {
		t.Fatal("hashed mutable content")
	}
	for _, other := range []string{root + "/nested/Containerfile", physicalTemp(t) + "/Containerfile"} {
		if d, _ := c.Digest("dev", false, other); d == before {
			t.Fatal("lost path identity")
		}
	}
	if err := os.Symlink(root, root+"/alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := load(t, "DEV_CONTAINERFILE=alias/../Containerfile").selectBuild(root, "launch"); err == nil {
		t.Fatal("cleaned away symlink")
	}
	if _, err := load(t, "DEV_CONTAINERFILE=alias/Containerfile", "DEV_IMAGE=img").selectBuild(root, "build"); err != nil {
		t.Fatal(err)
	}
}

func TestBuildPaths(t *testing.T) {
	project, external := physicalTemp(t), physicalTemp(t)
	file := external + "/Containerfile"
	writeFile(t, file, "FROM scratch")
	if err := os.Symlink(external, project+"/link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", project+"/Containerfile"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []Config{load(t), load(t, "DEV_CONTAINERFILE="+project+"/link/Containerfile"), load(t, "DEV_CONTAINERFILE="+file, "DEV_BUILD_CONTEXT=link")} {
		if _, err := c.Build(project, "build"); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Error(c, err)
		}
	}
	c := load(t, "DEV_CONTAINERFILE="+file, "DEV_BUILD_CONTEXT="+external)
	if got, err := c.Build(project, "build"); err != nil || got != (Build{file, file, external}) {
		t.Fatal(got, err)
	}
	writeFile(t, project+"/unreadable", "")
	if err := os.Chmod(project+"/unreadable", 0000); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"Containerfile", "missing", "unreadable", "link", external} {
		c := load(t, "DEV_IMAGE=fixture", "DEV_CONTAINERFILE="+input, "DEV_BUILD_CONTEXT=link")
		if got, err := c.Build(project, "build"); err != nil || got != (Build{}) {
			t.Error(input, got, err)
		}
	}
}

func TestLiteralReviewPaths(t *testing.T) {
	for _, paths := range [][]string{{"ci", "deploy"}, {"ci,deploy"}, {"*"}} {
		var settings []string
		for i, path := range paths {
			settings = append(settings, fmt.Sprintf("REVIEW_REQUIRED_PATHS_%d=%s", i, path))
		}
		if got := load(t, settings...).Arrays["REVIEW_REQUIRED_PATHS"]; !slices.Equal(got, paths) {
			t.Fatal(got)
		}
	}
}

func TestEgressEntries(t *testing.T) {
	longest := strings.Repeat("a.", 126) + "x"
	load(t, "EGRESS_ALLOW_0="+longest, "EGRESS_ALLOW_1=*."+longest)
	for _, name := range []string{"*", "*.org", "*.*.example.com", "*example.com", "a.*.com", "example.*", "*.example.com:80", "127.0.0.1", "*.127.1", "0177.0.1", "0x7F.0X1", "*.bad-.test", "*.a..test", longest + "x", "*." + longest + "x"} {
		if _, err := Load([]string{"JAILBOX_CONFIG_EGRESS_ALLOW_0=" + name}); err == nil || !strings.Contains(err.Error(), "*.github.com") {
			t.Errorf("%q: %v", name, err)
		}
	}
	exact := load(t, "EGRESS_ALLOW_0=example.com")
	wild := load(t, "EGRESS_ALLOW_0=*.example.com")
	if digest(t, exact) == digest(t, wild) || digest(t, wild) != digest(t, load(t, "EGRESS_ALLOW_0=*.example.com", "EGRESS_ALLOW_1=*.example.com")) {
		t.Fatal("digest lost wildcard or counted duplicate")
	}
}

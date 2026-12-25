package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestStrictGrammar(t *testing.T) {
	bad := []string{"UNKNOWN=x", "UNKNOWN=", "DEV_IMAGE=x,y", "DEV_IMAGE=x y", "DEV_IMAGE=$(id)", "DEV_IMAGE=x # comment", "DEV_IMAGE=\"x", "DEV_IMAGE =x", "EGRESS_ALLOW=x,,y", "EGRESS_ALLOW=x,", "EGRESS_ALLOW=,x", "EDITOR=invalid", "# comment\x00ignored", "\x00", "bad"}
	for i := 0; i <= 127; i++ {
		if i < 32 || i == 127 {
			bad = append(bad, fmt.Sprintf("DEV_IMAGE=a%cb", i))
		}
	}
	for _, v := range bad {
		if _, err := parsePolicy("test", "# header\n"+v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
	for _, k := range []string{"DEV_IMAGE", "HIDDEN_PATHS"} {
		_, err := parsePolicy("test", "# header\n"+k+"=secret\n\n# comment\n"+k+"=secret")
		if err == nil || strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "line 5: duplicate setting '"+k+"' (first set on line 2)") {
			t.Error(err)
		}
	}
}

func TestFilePolicy(t *testing.T) {
	root, _ := filepath.EvalSymlinks(t.TempDir())
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(project, "jailbox.conf")
	outside := filepath.Join(root, "outside")
	put(t, outside, "DEV_IMAGE=outside")
	reject := func(path string) {
		t.Helper()
		if _, err := loadPolicy(project, path); err == nil {
			t.Error("accepted", path)
		}
	}
	reject(outside)
	if err := os.Symlink(outside, def); err != nil {
		t.Fatal(err)
	}
	reject(outside)
	if err := os.Remove(def); err != nil {
		t.Fatal(err)
	}
	put(t, def, "EDITOR=invalid")
	if err := os.Symlink(project, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{root + "/alias/../outside", project, "bad\tpath", "missing"} {
		reject(path)
	}
	p, err := loadPolicy(project, outside)
	if err != nil || !slices.Equal(p["PROTECTION_ANCHORS"], []string{"jailbox.conf"}) {
		t.Fatal(p, err)
	}
	put(t, filepath.Join(project, "selected,prod"), "\t# header\r\n DEV_IMAGE=\"alpine:3\" \r\nEDITOR=code\nEGRESS_ALLOW='x,x,y'\nPROTECTION_ANCHORS=a,a,jailbox.conf\nREVIEW_REQUIRED_PATHS=b\nHIDDEN_PATHS=\nWRITABLE_PATHS=src,build,src")
	p, err = loadPolicy(project, "selected,prod")
	if err != nil {
		t.Fatal(err)
	}
	var warning bytes.Buffer
	env, hosts := p.environment([]string{"OTHER=a\nb", "JAILBOX_CONFIG_EDITOR=secret", "JAILBOX_CONFIG_UNKNOWN=secret", "_JAILBOX_LAUNCH_CHECK=secret"}, "codium", &warning)
	if !slices.Equal(hosts, []string{"x", "y", "github.com", "githubusercontent.com"}) || strings.Contains(warning.String(), "secret") || !strings.Contains(warning.String(), "JAILBOX_CONFIG_UNKNOWN") {
		t.Error(hosts, warning.String())
	}
	expected := []string{"OTHER=a\nb", "JAILBOX_CONFIG_DEV_IMAGE=alpine:3", "JAILBOX_CONFIG_EGRESS_ALLOW_0=x", "JAILBOX_CONFIG_EGRESS_ALLOW_1=y", "JAILBOX_CONFIG_EGRESS_ALLOW_2=github.com", "JAILBOX_CONFIG_EGRESS_ALLOW_3=githubusercontent.com", "JAILBOX_CONFIG_PROTECTION_ANCHORS_0=a", "JAILBOX_CONFIG_PROTECTION_ANCHORS_1=a", "JAILBOX_CONFIG_PROTECTION_ANCHORS_2=jailbox.conf", "JAILBOX_CONFIG_PROTECTION_ANCHORS_3=selected,prod", "JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_0=b", "JAILBOX_CONFIG_HIDDEN_PATHS=", "JAILBOX_CONFIG_WRITABLE_PATHS_0=src", "JAILBOX_CONFIG_WRITABLE_PATHS_1=build", "JAILBOX_CONFIG_WRITABLE_PATHS_2=src"}
	slices.Sort(env)
	slices.Sort(expected)
	if !slices.Equal(expected, env) {
		t.Fatal(env)
	}
}

func TestMappings(t *testing.T) {
	if err := checkMappings(); err != nil {
		t.Fatal(err)
	}
	for _, keys := range []*[]string{&frontendKeys, &arrayKeys, &commands, &options, &argumentCommands} {
		old := *keys
		*keys = append(*keys, "FUTURE")
		if err := checkMappings(); err == nil || !strings.Contains(err.Error(), "FUTURE") {
			t.Error(err)
		}
		*keys = old
	}
	old := scalarKeys
	defer func() { scalarKeys = old }()
	scalarKeys = append(scalarKeys, "FUTURE")
	p, err := parsePolicy("test", "FUTURE=value\nEGRESS_ALLOW=")
	if err != nil {
		t.Fatal(err)
	}
	env, _ := p.environment(nil, "code", nil)
	if !slices.Equal(env, []string{"JAILBOX_CONFIG_FUTURE=value", "JAILBOX_CONFIG_EGRESS_ALLOW="}) {
		t.Fatal(env)
	}
	for _, arg := range append(options, commands...) {
		if strings.HasPrefix(arg, "-") {
			if _, err := parseArgs([]string{"--config", arg}); err == nil {
				t.Error(arg)
			}
		}
	}
	for _, arg := range []string{"up", "--undeclared", "./--clean"} {
		if in, err := parseArgs([]string{"--config", arg}); err != nil || in.config != arg {
			t.Error(arg)
		}
	}
}

func initAssets(t *testing.T) string {
	t.Helper()
	assets := t.TempDir()
	for _, dir := range []string{"host/frontend", "libexec/images"} {
		if err := os.MkdirAll(filepath.Join(assets, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	config, err := os.ReadFile("../../jailbox.conf.template")
	if err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(assets, "host/frontend/jailbox.conf.template"), string(config))
	put(t, filepath.Join(assets, "libexec/images/Containerfile.template"), "FROM docker.io/library/debian:12\n")
	return assets
}

func TestInitializeEmpty(t *testing.T) {
	root := t.TempDir()
	assets := initAssets(t)
	if err := initialize(t.Context(), root, assets); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"jailbox.conf": "host/frontend/jailbox.conf.template", "Containerfile": "libexec/images/Containerfile.template"} {
		template, err := os.ReadFile(filepath.Join(assets, path))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || !bytes.Equal(got, template) {
			t.Fatalf("%s differs from template: %v", name, err)
		}
	}
}

func TestInitialize(t *testing.T) {
	assets := initAssets(t)
	root := t.TempDir()
	for _, dir := range []string{".env", ".git/hooks", ".github/workflows"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".git/config", "AGENTS.md", "CLAUDE.md"} {
		put(t, filepath.Join(root, name), "")
	}
	if err := initialize(t.Context(), root, assets); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "jailbox.conf"))
	if !strings.HasSuffix(string(raw), "# .env\n# .git/hooks\n# .git/config\n# AGENTS.md\n# CLAUDE.md\n# .github/workflows\n") || !bytes.Contains(raw, []byte("# EPHEMERAL_HOME=false\n")) || !bytes.Contains(raw, []byte("# OR build a development image.")) {
		t.Fatal(string(raw))
	}
	values, err := parsePolicy("template", string(raw))
	if err != nil {
		t.Fatal(err)
	}
	selected := strings.Replace(string(raw), "\nREADONLY_PATHS=\n", "\nREADONLY_PATHS=AGENTS.md,CLAUDE.md\n", 1)
	if p, err := parsePolicy("selected", selected); err != nil || !slices.Equal(p["READONLY_PATHS"], []string{"AGENTS.md", "CLAUDE.md"}) {
		t.Fatal("could not enable suggestions", err)
	}
	if _, ok := values["EPHEMERAL_HOME"]; ok {
		t.Fatal("explicit retention")
	}
	for _, entry := range defaults {
		k, v, _ := strings.Cut(entry, "=")
		if _, ok := values[k]; (!ok && k != "EPHEMERAL_HOME") || values.get(k) != v {
			t.Errorf("template differs for %s", k)
		}
	}
	for _, name := range []string{"jailbox.conf", "Containerfile"} {
		if info, err := os.Stat(filepath.Join(root, name)); err != nil || info.Mode() != 0600 {
			t.Fatal(info, err)
		}
	}
	if err := initialize(t.Context(), root, assets); err == nil {
		t.Fatal("overwrote")
	}
	if err := os.Remove(filepath.Join(assets, "libexec/images/Containerfile.template")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Containerfile", "Dockerfile", ".devcontainer/Containerfile", ".devcontainer/Dockerfile"} {
		for _, kind := range []string{"file", "dir", "link"} {
			dir := t.TempDir()
			candidate := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(candidate), 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "file":
				put(t, candidate, "original")
			case "dir":
				err = os.Mkdir(candidate, 0700)
			case "link":
				err = os.Symlink("missing", candidate)
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := initialize(t.Context(), dir, assets); err != nil {
				t.Fatal(err)
			}
			if name != "Containerfile" {
				if _, err := os.Lstat(filepath.Join(dir, "Containerfile")); !os.IsNotExist(err) {
					t.Fatal("shadowed", candidate)
				}
			}
		}
	}
}

func TestInitializeDevcontainerParent(t *testing.T) {
	root := t.TempDir()
	put(t, filepath.Join(root, ".devcontainer"), "regular file")
	if err := initialize(t.Context(), root, initAssets(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Containerfile")); err != nil {
		t.Fatal(err)
	}

	root = t.TempDir()
	parent := filepath.Join(root, ".devcontainer")
	if err := os.Symlink(".devcontainer", parent); err != nil {
		t.Fatal(err)
	}
	if err := initialize(t.Context(), root, initAssets(t)); err == nil {
		t.Fatal("ignored symlink loop")
	}
	for _, name := range []string{"jailbox.conf", "Containerfile"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Fatal("unexpected template", name, err)
		}
	}
}

func TestInitializeUnsearchableDevcontainer(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can search directories without execute permission")
	}
	root := t.TempDir()
	parent := filepath.Join(root, ".devcontainer")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(parent, 0400); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0700)
	if err := initialize(t.Context(), root, initAssets(t)); !os.IsPermission(err) {
		t.Fatalf("expected inspection failure, got %v", err)
	}
}

func TestInitializationFailure(t *testing.T) {
	assets := initAssets(t)
	dir := t.TempDir()
	names := []string{"jailbox.conf", "Containerfile"}
	put(t, filepath.Join(dir, "Containerfile"), "concurrent")
	if err := publishTemplates(t.Context(), dir, assets, names); err == nil {
		t.Fatal("overwrote racing file")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := initialize(ctx, dir, assets); err == nil {
		t.Fatal("cancelled init succeeded")
	}
	if err := initialize(t.Context(), dir, "missing"); err == nil {
		t.Fatal("missing template accepted")
	}
	files, _ := os.ReadDir(dir)
	data, _ := os.ReadFile(filepath.Join(dir, "Containerfile"))
	if len(files) != 1 || string(data) != "concurrent" {
		t.Fatal(files, string(data))
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- initialize(t.Context(), dir, assets) }()
	}
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("expected one winner")
	}
}

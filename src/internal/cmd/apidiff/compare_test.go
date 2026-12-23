package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/configapi"
)

func copySurface(t *testing.T) configapi.Surface {
	t.Helper()
	data, err := json.Marshal(configapi.Public)
	if err != nil {
		t.Fatal(err)
	}
	s, err := decode(data, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func expect(t *testing.T, c changes, level string, items ...string) {
	t.Helper()
	if c.level() != level {
		t.Fatalf("want %s, got %s %v", level, c.level(), c.lines)
	}
	for _, item := range items {
		if !strings.Contains(strings.Join(c.lines, "\n"), item) {
			t.Errorf("missing %q in %v", item, c.lines)
		}
	}
}

func TestMembership(t *testing.T) {
	old := configapi.Public
	for _, tc := range []struct {
		label, level string
		edit         func(*configapi.Surface)
	}{
		{"DEV_IMAGE", "breaking", func(s *configapi.Surface) { s.Keys = s.Keys[1:] }},
		{"machine array", "breaking", func(s *configapi.Surface) { s.Keys[0].Type = "array" }},
		{"frontend scalar", "breaking", func(s *configapi.Surface) { s.Keys[0].Namespace = "frontend" }},
		{"NEW_KEY", "added", func(s *configapi.Surface) {
			s.Keys = append(s.Keys, configapi.Key{Name: "NEW_KEY", Type: "scalar", Namespace: "machine"})
		}},
		{"jailbox --config", "breaking", func(s *configapi.Surface) { s.Jailbox = s.Jailbox[1:] }},
		{"jailbox stop", "breaking", func(s *configapi.Surface) { s.Jailbox[8].Name = "halt" }},
		{"jailcore stop", "breaking", func(s *configapi.Surface) { s.Jailcore[1].Name = "halt" }},
		{"jailcore --config", "breaking", func(s *configapi.Surface) { s.Jailcore = append(s.Jailcore, s.Jailbox[0]); s.Jailbox = s.Jailbox[1:] }},
		{"jailbox up", "added", func(s *configapi.Surface) { s.Jailbox = append(s.Jailbox, s.Jailcore[0]) }},
		{"jailcore --config", "added", func(s *configapi.Surface) { s.Jailcore = append(s.Jailcore, s.Jailbox[0]) }},
		{"review-apply approved", "breaking", func(s *configapi.Surface) { s.Results[0] = "approved" }},
		{"review-apply applied", "breaking", func(s *configapi.Surface) { s.Results = s.Results[1:] }},
		{"review-apply pending", "added", func(s *configapi.Surface) { s.Results = append(s.Results, "pending") }},
	} {
		t.Run(tc.label, func(t *testing.T) {
			s := copySurface(t)
			tc.edit(&s)
			expect(t, compare(old, s), tc.level, tc.label)
		})
	}
	s := copySurface(t)
	for i, k := range s.Keys {
		if k.Name == "EPHEMERAL_HOME" {
			s.Keys[i].Default = "true"
		}
	}
	expect(t, compare(old, s), "unchanged")
	s.Jailcore[0].Lifecycle = false
	s.Jailbox[0].Help = "more detail"
	expect(t, compare(old, s), "unchanged")
}

func TestReaderRules(t *testing.T) {
	for _, tc := range []struct{ name, level string }{
		{"status", "breaking"}, {"config-schema", "breaking"}, {"connection-info", "added"}, {"review-prepare", "added"},
	} {
		s := copySurface(t)
		output := s.Outputs[tc.name]
		output.Ignore = "trailing fields"
		output.Fields = append(output.Fields, configapi.Field{Name: "extra", Type: "string"})
		s.Outputs[tc.name] = output
		expect(t, compare(configapi.Public, s), tc.level, tc.name+".extra")
		expect(t, compare(s, configapi.Public), "breaking", tc.name+".extra")
	}
	old := copySurface(t)
	info := old.Outputs["connection-info"]
	info.Fields = info.Fields[:5]
	old.Outputs["connection-info"] = info
	expect(t, compare(old, configapi.Public), "added", "connection-info.git_relay", "connection-info.ephemeral_home")
	s := copySurface(t)
	fields := s.Outputs["connection-info"].Fields
	fields[0], fields[1] = fields[1], fields[0]
	fields[2].Type = "changed"
	expect(t, compare(configapi.Public, s), "breaking", "reordered", "remote_path", "changed")
	fields[0], fields[1] = fields[1], fields[0]
	fields[2] = configapi.Public.Outputs["connection-info"].Fields[2]
	fields[1], fields[5] = fields[5], fields[1]
	expect(t, compare(old, s), "breaking", "git_relay")
}

func TestCombinedCLI(t *testing.T) {
	data, err := os.ReadFile("testdata/v0.5.2.txt")
	if err != nil {
		t.Fatal(err)
	}
	old, err := legacy(string(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(old.Keys) != 13 || len(old.Jailbox) != 16 {
		t.Fatalf("unexpected declarations %+v", old)
	}
	split := configapi.Public
	split.Keys = old.Keys
	expect(t, compare(old, split), "breaking", "jailcore up", "jailcore shell", "jailcore exec", "jailcore validate", "jailcore --clean")
	if _, err := legacy(string(data[:100])); err == nil {
		t.Error("accepted incomplete declarations")
	}
}

func TestPastTree(t *testing.T) {
	sourceRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	for _, file := range []string{"go.mod", "internal/configapi/api.go", "internal/configapi/cmd/print/main.go"} {
		path := "src/" + file
		data, err := os.ReadFile(sourceRoot + "/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "src")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "past")
	commit := git("rev-parse", "HEAD")
	if err := os.Remove("src/internal/configapi/api.go"); err != nil {
		t.Fatal(err)
	}
	s, err := at(commit, true)
	if err != nil || s.Revision != commit || len(s.Keys) != len(configapi.Public.Keys) {
		t.Fatalf("past tree %v %v", s, err)
	}
	if _, err := at(strings.Repeat("0", 40), true); err == nil {
		t.Error("accepted missing revision")
	}
	data, _ := json.Marshal(s)
	if _, err := decode(data, "wrong"); err == nil {
		t.Error("accepted wrong revision")
	}
	s.Schema++
	data, _ = json.Marshal(s)
	if _, err := decode(data, commit); err == nil {
		t.Error("accepted unknown schema")
	}
}

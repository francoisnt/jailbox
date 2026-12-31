package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestConnection(t *testing.T) {
	records := []string{"ssh_config\t/a \"quoted\"\\path", "ssh_host\ttest.1-a", "remote_path\t/project", "project_id\t012345abcdef", "proxy_url\thttp://10.0.0.2:8888", "git_relay\thold", "ephemeral_home\ttrue"}
	pack := func(items []string) string { return strings.Join(items, "\x00") + "\x00" }
	valid := pack(records)
	for _, s := range []string{valid, valid + "future\t\n\xff\t\x00other\t\x00", strings.Replace(valid, "http://10.0.0.2:8888", "", 1)} {
		c, err := parseConnection(s)
		if err != nil || len(c) != 7 || c["ssh_config"] != "/a \"quoted\"\\path" {
			t.Fatal(c, err)
		}
	}
	reject := func(s string) {
		t.Helper()
		if v, err := parseConnection(s); err == nil || v != nil {
			t.Errorf("accepted %q", s)
		}
	}
	reject("")
	reject(records[1] + "\x00" + valid)
	for _, s := range []string{"\x00", "missing\x00", "Bad\tx\x00", "bad-name\tx\x00", "ssh_host\tx\x00", "x\t1\x00x\t2\x00", "x\tpartial"} {
		reject(valid + s)
	}
	for i, values := range [][]string{{"relative", "/", "/a\nb", "/a\tb"}, {"-option", "bad host", "bad\x7f", "host;command"}, {"relative", "/", "/a\nb"}, {"ABCDEF012345", "012345abcdef0", "../traversal"}, {"https://10.0.0.2:8888", "http://256.0.0.2:8888", "http://10.0.0.2:80", "http://example.com:8888"}, {"off", "unknown", "1"}, {"unknown", "1"}} {
		reject(pack(records[:i]))
		reject(strings.TrimSuffix(pack(records[:i+1]), "\x00"))
		if i != 4 {
			values = append(values, "")
		}
		for _, v := range values {
			altered := slices.Clone(records)
			key, _, _ := strings.Cut(records[i], "\t")
			altered[i] = key + "\t" + v
			reject(pack(altered))
		}
	}
}

func TestSettings(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "profile")
	path := filepath.Join(profile, "User", "settings.json")
	config := "/tmp/a \"quoted\"\\config é 😀"
	write := func(config string) {
		t.Helper()
		if err := writeSettings(profile, config); err != nil {
			t.Fatal(err)
		}
	}
	read := func() []byte {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write(config)
	var actual map[string]any
	if err := json.Unmarshal(read(), &actual); err != nil || !reflect.DeepEqual(actual, map[string]any{"remote.SSH.configFile": config, "remote.SSH.enableAgentForwarding": false, "remote.autoForwardPorts": false, "files.readonlyFromPermissions": true}) {
		t.Fatal(actual, err)
	}
	old := `{
 // My preferences
 "custom": {"nested": [1, 2,],},
 "remote.SSH.configFile": "old",
 "remote.SSH.enableAgentForwarding": true,
 "remote.autoForwardPorts": true,
 "http.proxy": "http://personal", /* end */
}`
	put(t, path, old)
	write("/new")
	expected := strings.Replace(strings.Replace(old, "old", "/new", 1), "true", "false", 1)
	if string(read()) != expected {
		t.Fatal(string(read()))
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode() != 0600 {
		t.Fatal(info, err)
	}
	write("/new")
	again, _ := os.Stat(path)
	if !os.SameFile(info, again) {
		t.Fatal("rewrote unchanged profile")
	}
	put(t, path, `{"nested":true,}`)
	write("/new")
	if data := string(read()); strings.Contains(data, "autoForward") || strings.Contains(data, "readonly") || strings.Contains(data, "http.proxy") || !strings.Contains(data, "false,") {
		t.Fatal(data)
	}
	original := read()
	put(t, path, "{}")
	if err := publishSettings(path, original, []byte("changed")); err == nil || string(read()) != "{}" {
		t.Fatal("lost concurrent edit")
	}
	if err := publishSettings(path, nil, original); err == nil || string(read()) != "{}" {
		t.Fatal("lost concurrent creation")
	}
	for _, v := range []string{"/a\n", "/\xff", "/\xc0\x80", "/\xed\xa0\x80", "/\xf4\x90\x80\x80"} {
		if err := writeSettings(profile, v); err == nil || string(read()) != "{}" {
			t.Error("accepted invalid path")
		}
	}
	for _, bad := range []string{"", "{", "[]", "null", "\xff", `{"remote.SSH.configFile":1,"remote.SSH.configFile":2}`} {
		put(t, path, bad)
		if err := writeSettings(profile, "/new"); err == nil || string(read()) != bad {
			t.Error("overwrote", bad)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	write("/new")
	if strings.Contains(string(read()), "autoForward") {
		t.Fatal("restored deleted defaults")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("absent", path); err != nil {
		t.Fatal(err)
	}
	if err := writeSettings(profile, "/new"); err == nil {
		t.Fatal("accepted symlink")
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Fatal("temporary file leaked", entries)
	}
}

func TestWatchLimit(t *testing.T) {
	dir := t.TempDir()
	script, err := os.ReadFile("../../tests/fixtures/editor-client/watcher-ssh.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ssh"), script, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("WATCHER_ARGS", filepath.Join(dir, "args"))
	c := connection{"ssh_config": "/host/config with spaces", "ssh_host": "jailbox-test"}
	for _, limit := range []string{"65536", "065536", "524288", "1048576", "", "invalid", "65536 extra", "65536" + strings.Repeat("\n", 32<<10), "999999999999999999999999999999"} {
		t.Setenv("WATCHER_LIMIT", limit)
		var out bytes.Buffer
		warnEditor(t.Context(), c, "code", &out)
		if limit == "65536" || limit == "065536" {
			for _, s := range []string{limit + " in the container", "Podman VM on macOS", "/etc/sysctl.d/60-jailbox-inotify.conf"} {
				if !strings.Contains(out.String(), s) {
					t.Fatal(out.String())
				}
			}
		} else if strings.Contains(out.String(), "fs.inotify") {
			t.Fatal(out.String())
		}
	}
	data, _ := os.ReadFile(filepath.Join(dir, "args"))
	if !strings.Contains(string(data), "-n\n-F\n/host/config with spaces\n-o\nBatchMode=yes") || !strings.Contains(string(data), "jailbox-test\n"+editorProbe) {
		t.Fatal(string(data))
	}
	t.Setenv("WATCHER_LIMIT", "65536")
	t.Setenv("EDITOR_LIBC", strings.Repeat("x", 32<<10))
	var out bytes.Buffer
	warnEditor(t.Context(), c, "code", &out)
	if !strings.Contains(out.String(), "fs.inotify") || !strings.Contains(out.String(), "could not identify") {
		t.Fatal(out.String())
	}
	t.Setenv("EDITOR_LIBC", "glibc 2.27 x86_64")
	t.Setenv("WATCHER_LIMIT", "unavailable")
	out.Reset()
	warnEditor(t.Context(), c, "code", &out)
	if !strings.Contains(out.String(), "glibc 2.27") || strings.Contains(out.String(), "fs.inotify") {
		t.Fatal(out.String())
	}
	t.Setenv("WATCHER_LIMIT", "65536")
	t.Setenv("WATCHER_STATUS", "255")
	out.Reset()
	warnEditor(t.Context(), c, "code", &out)
	if strings.Contains(out.String(), "fs.inotify") || !strings.Contains(out.String(), "could not identify") {
		t.Fatal(out.String())
	}
	t.Setenv("WATCHER_HANG_PID", filepath.Join(dir, "pid"))
	start := time.Now()
	warnEditor(t.Context(), c, "code", &out)
	if elapsed := time.Since(start); elapsed > 12*time.Second || elapsed < 4*time.Second {
		t.Fatal(elapsed)
	}
}

func TestEditorLibc(t *testing.T) {
	for _, tc := range []struct{ mode, report, want string }{
		{"code", "glibc 2.27 x86_64\n", "glibc 2.28"},
		{"code", "glibc 2.28 x86_64\n", ""},
		{"codium", "glibc 2.27 x86_64\n", "server needs glibc 2.28"},
		{"codium", "glibc 2.28 x86_64\n", "file watcher needs glibc 2.30 or newer. Its SQLite module needs 2.29"},
		{"codium", "glibc 2.29 x86_64\n", "file watcher needs glibc 2.30"},
		{"codium", "glibc 2.30 x86_64\n", ""},
		{"codium", "glibc 2.28 aarch64\n", ""},
		{"codium", "musl libc (aarch64)\nVersion 1.2.2\n", "musl 1.2.3"},
		{"codium", "musl libc (x86_64)\nVersion 1.2.3\nDynamic Program Loader\n", ""},
		{"code", "musl libc (x86_64)\nVersion 1.2.5\n", "EDITOR=codium"},
		{"code", "", "could not identify"},
		{"code", "glibc 2.27 x86_64\n\x1b[31m", "could not identify"},
	} {
		var out bytes.Buffer
		warnLibc(tc.mode, tc.report, &out)
		if (out.Len() == 0) != (tc.want == "") || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "\x1b") {
			t.Errorf("%s %q: got %q, want %q", tc.mode, tc.report, out.String(), tc.want)
		}
	}
}

package wrapper

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestImageEnvironment(t *testing.T) {
	const literal = "a b='\\\"; $(exit 37) # AllowUsers root"
	entries := []string{"PATH=/opt/tools:/bin", "LANG=parent", "LANG=child", "EMPTY=", "GIT_EDITOR=" + literal, "GIT_OTHER=kept", "XDG_DATA_DIRS=/shared", "XDG_CONFIG_DIRS=/etc", "ftp_proxy=image", "MULTI=private\nPermitRootLogin yes", "SHLVL=private", "BROKEN=private\x00", "BAD-NAME=private", "TOO_LONG=" + strings.Repeat("x", 131072)}
	reserved := strings.Fields("HOME USER LOGNAME SHELL PWD HOSTNAME TERM SSH_AUTH_SOCK SSH_CONNECTION JAILBOX_FILTERED GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_CONFIG XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME XDG_CACHE_HOME XDG_RUNTIME_DIR")
	proxies := strings.Fields("HTTP_PROXY HTTPS_PROXY http_proxy https_proxy NO_PROXY no_proxy ALL_PROXY all_proxy")
	for _, key := range slices.Concat(reserved, proxies) {
		entries = append(entries, key+"=image")
	}
	for _, filtered := range []bool{false, true} {
		var warnings strings.Builder
		got := imageEnvironment(entries, filtered, &warnings)
		for _, key := range reserved {
			if _, ok := got[key]; ok || strings.Contains(warnings.String(), `"`+key+`"`) {
				t.Fatal(key)
			}
		}
		for _, key := range proxies {
			if _, ok := got[key]; ok == filtered || !filtered && got[key] != "image" || strings.Contains(warnings.String(), key) {
				t.Fatal(key)
			}
		}
		for key, want := range map[string]string{"MULTI": "private\nPermitRootLogin yes", "LANG": "child", "EMPTY": "", "GIT_EDITOR": literal, "GIT_OTHER": "kept", "XDG_DATA_DIRS": "/shared", "XDG_CONFIG_DIRS": "/etc", "ftp_proxy": "image", "PATH": "/opt/tools:/bin"} {
			if v, ok := got[key]; !ok || v != want {
				t.Fatal(key)
			}
		}
		for _, key := range []string{"SHLVL", "BROKEN", "BAD-NAME", "TOO_LONG"} {
			if _, ok := got[key]; ok || !strings.Contains(warnings.String(), key) {
				t.Fatal(key)
			}
		}
		for _, text := range []string{"private", "PermitRootLogin", "xxxx", literal} {
			if strings.Contains(warnings.String(), text) {
				t.Fatal("value in warning")
			}
		}
	}
}

func TestFallbackPath(t *testing.T) {
	for _, entries := range [][]string{nil, {"PATH="}, {"PATH=.:/bin"}, {"PATH=/bin:"}, {"PATH=/usr/bin::/bin"}, {"PATH=/bin\nAllowUsers root"}} {
		var warnings strings.Builder
		env := imageEnvironment(entries, false, &warnings)
		if _, ok := env["PATH"]; ok || env["JAILBOX_IMAGE_PATH"] != "" || !strings.Contains(warnings.String(), "SSH PATH") || strings.Contains(warnings.String(), "/bin") {
			t.Fatal(entries, warnings.String())
		}
	}
}

func TestRestoreStartup(t *testing.T) {
	t.Setenv("JAILBOX_BASH_ENV", "image")
	t.Setenv("JAILBOX_ENV", "image")
	t.Setenv("BASH_ENV", "changed")
	t.Setenv("ENV", "")
	if err := os.Unsetenv("ENV"); err != nil {
		t.Fatal(err)
	}
	if err := RestoreStartup(); err != nil || os.Getenv("ENV") != "image" || os.Getenv("BASH_ENV") != "changed" || os.Getenv("JAILBOX_ENV") != "" {
		t.Fatal("lost startup setting", err)
	}
}

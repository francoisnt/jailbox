package main

import (
	"slices"
	"testing"
)

func TestManagementEnvironment(t *testing.T) {
	gitInputs := []string{"GIT_INDEX_FILE", "GIT_DIR", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0", "GIT_ALLOW_PROTOCOL"}
	unrelated := []string{"BASH_ENV", "ENV", "LD_PRELOAD", "GIT_CONFIG_GLOBAL", "GIT_EXEC_PATH"}
	for _, key := range slices.Concat(gitInputs, unrelated, []string{"HOME", "PATH", "JAILBOX_RUNTIME_VERSION", "JAILBOX_SSH_PROXY_URL", "TZ"}) {
		t.Setenv(key, "fixture")
	}
	for _, op := range []string{"bootstrap", "start", "git-config", "git-hooks", "review-upload", "reconcile-permissions", "git", "check-commit", "downloader"} {
		got := managementEnvironment(op)
		if got["PATH"] != "/usr/sbin:/usr/bin:/sbin:/bin" || got["HOME"] != "/home/jailbox" && op != "downloader" {
			t.Fatal(op, "unexpected tool or home selection")
		}
		for _, key := range unrelated {
			if _, ok := got[key]; ok {
				t.Errorf("%s inherited %s", op, key)
			}
		}
		for _, key := range gitInputs {
			if (got[key] == "fixture") != (op == "git" || op == "check-commit") {
				t.Errorf("%s incorrectly handled %s", op, key)
			}
		}
		for _, key := range []string{"JAILBOX_RUNTIME_VERSION", "JAILBOX_SSH_PROXY_URL", "TZ"} {
			if (got[key] == "fixture") != (op == "start" || op == "bootstrap") {
				t.Errorf("%s incorrectly handled %s", op, key)
			}
		}
	}
}

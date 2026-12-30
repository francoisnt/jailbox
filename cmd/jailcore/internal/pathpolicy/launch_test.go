package pathpolicy

import (
	"os"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/configuration"
)

func TestLaunchRules(t *testing.T) {
	host, clone, dir := t.TempDir(), t.TempDir(), t.TempDir()+"/rules"
	for _, path := range []string{host + "/open/protected/lane", clone + "/open/protected"} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{host + "/open/selected.conf", clone + "/open/clone-only", clone + "/open/protected/edit"} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := configuration.Load([]string{
		"JAILBOX_CONFIG_WRITABLE_PATHS_0=open", "JAILBOX_CONFIG_WRITABLE_PATHS_1=open/protected/lane", "JAILBOX_CONFIG_WRITABLE_PATHS_2=open/protected/unknown",
		"JAILBOX_CONFIG_READONLY_PATHS_0=open/protected", "JAILBOX_CONFIG_READONLY_PATHS_1=open/clone-only", "JAILBOX_CONFIG_READONLY_PATHS_2=open/neither",
		"JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_0=open/protected/edit", "JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_1=review-missing", "JAILBOX_CONFIG_PROTECTION_ANCHORS_0=open/selected.conf"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Resolve(host, "initialize", "", false); err == nil || !strings.Contains(err.Error(), "path does not exist") {
		t.Fatal(err)
	}
	p, err := c.Resolve(host, "initialize", "", true)
	if err != nil || !p.Writable || len(p.Overlays)+len(p.Hidden) != 0 {
		t.Fatal(p, err)
	}
	var warnings strings.Builder
	digest, commit := strings.Repeat("1", 64), strings.Repeat("2", 40)
	publish := func() error {
		return PublishFile(p, &warnings, Launch{Directory: dir, Mode: "hold", Digest: digest, Commit: commit, Project: host, Source: clone})
	}
	if err := publish(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"open/neither", "review-missing", "open/protected/unknown"} {
		if !strings.Contains(warnings.String(), `"`+name+`" is absent from both checkouts`) {
			t.Error(warnings.String())
		}
	}
	if strings.Count(warnings.String(), "Warning:") != 3 {
		t.Fatal(warnings.String())
	}
	path := dir + "/path-policy.txt"
	if info, err := os.Stat(path); err != nil || info.Mode() != 0444 {
		t.Fatal(info, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"Configuration digest: " + digest, "Host commit: " + commit, "ro\topen/neither", "anchor\topen/selected.conf", "review\treview-missing"} {
		if !strings.Contains(string(data), line+"\n") {
			t.Errorf("missing %q in %s", line, data)
		}
	}
	if err := publish(); err == nil {
		t.Error("overwrote launch rules")
	}
	if _, err := os.Stat(clone + "/open/protected/lane"); !os.IsNotExist(err) {
		t.Error("created absent lane")
	}
}

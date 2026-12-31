package gitrelay

import (
	"strings"
	"testing"
)

func TestRelayModeSpellings(t *testing.T) {
	for _, value := range []string{"hold", "direct"} {
		if mode, err := ParseMode(value); err != nil || string(mode) != value {
			t.Errorf("mode %q: %q, %v", value, mode, err)
		}
	}
	for _, value := range []string{"", "off", "DIRECT", "true", " direct"} {
		if _, err := ParseMode(value); err == nil {
			t.Errorf("invalid mode %q accepted", value)
		}
	}
}

func TestSeparateRelayAuthorization(t *testing.T) {
	review := Registration{Remote: ReviewRemote{Name: "jailbox"}, Available: true}
	remotes := []string{"origin", "team/fork"}
	hold, err := NewAuthorization(ModeHold, remotes, review)
	if err != nil {
		t.Fatal(err)
	}
	remotes[0] = "changed after launch"
	for _, remote := range []string{"origin", "team/fork"} {
		if err := hold.Check(remote, "git-upload-pack"); err != nil {
			t.Errorf("hold fetch: %v", err)
		}
		if err := hold.Check(remote, "git-receive-pack"); err == nil || !strings.Contains(err.Error(), "fetch the jailbox remote") {
			t.Errorf("hold push: %v", err)
		}
	}
	for _, request := range [][2]string{{"changed after launch", "git-upload-pack"}, {"unknown", "git-upload-pack"}, {"origin", "git-upload-pack extra"}, {"origin", "other-command"}} {
		if err := hold.Check(request[0], request[1]); err == nil {
			t.Errorf("non-authorized request accepted: %q", request)
		}
	}

	policy, err := NewAuthorization(ModeDirect, []string{"origin"}, review)
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"git-upload-pack", "git-receive-pack"} {
		if err := policy.Check("origin", service); err != nil {
			t.Errorf("direct %s: %v", service, err)
		}
		if err := policy.Check("unknown", service); err == nil {
			t.Errorf("direct accepted unknown remote")
		}
	}
	blocked, err := NewAuthorization(ModeHold, []string{"origin"}, Registration{Remote: ReviewRemote{Name: "jailbox"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := blocked.Check("origin", "git-receive-pack"); err == nil || !strings.Contains(err.Error(), "already has a remote named jailbox") {
		t.Errorf("review collision diagnostic: %v", err)
	}
	if err := (Authorization{}).Check("origin", "git-upload-pack"); err == nil {
		t.Error("uninitialized policy was permissive")
	}
}

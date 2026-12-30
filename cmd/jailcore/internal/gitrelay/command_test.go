package gitrelay

import (
	"os"
	"testing"
)

func TestStateHome(t *testing.T) {
	t.Setenv("HOME", "/home/developer")
	for _, tc := range []struct{ setting, want string }{
		{"", "/home/developer/.local/state"},
		{"/state", "/state"},
		{"relative", "relative"}, // Validation must see the original path.
	} {
		t.Setenv("XDG_STATE_HOME", tc.setting)
		if got, err := StateHome(); err != nil || got != tc.want {
			t.Fatalf("XDG_STATE_HOME=%q: got %q, %v", tc.setting, got, err)
		}
	}
	if err := os.Unsetenv("XDG_STATE_HOME"); err != nil {
		t.Fatal(err)
	}
	if got, err := StateHome(); err != nil || got != "/home/developer/.local/state" {
		t.Fatal(got, err)
	}
	t.Setenv("HOME", "")
	if _, err := StateHome(); err == nil {
		t.Fatal("accepted missing HOME without XDG_STATE_HOME")
	}
}

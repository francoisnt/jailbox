package resources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHomeEligibility(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	generation := strings.Repeat("a", 64)
	for _, tc := range []struct{ stored, requested, observed, generation, want string }{
		{"true", "true", "absent", "plain", "orphaned"},
		{"true", "false", "failed", "plain", "unknown-container"},
		{"true", "false", "present", "plain", "ephemeral"},
		{"false", "true", "absent", "plain", "persistent"},
		{"false", "false", "absent", "plain", "ok"},
		{"true", "true", "present", "plain", "ok"},
		{"corrupt", "true", "absent", "plain", "corrupt"},
		{"true", "true", "absent", generation, "pending"},
		{"false", "true", "absent", generation, "pending"},
	} {
		if got, err := CheckHome(t.Context(), Home{dir, tc.stored, tc.generation, tc.observed, tc.requested}); err != nil || got != tc.want {
			t.Errorf("%+v got %s %v", tc, got, err)
		}
	}
	record := filepath.Join(dir, "home-setup-complete")
	for _, tc := range []struct {
		data string
		mode os.FileMode
		want string
	}{
		{generation, 0600, "pending"}, {generation + "\n", 0644, "pending"}, {generation + "\n", 0600, "ok"}, {generation + "\n", 0400, "pending"},
	} {
		if err := os.WriteFile(record, []byte(tc.data), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(record, tc.mode); err != nil {
			t.Fatal(err)
		}
		if got, err := CheckHome(t.Context(), Home{dir, "false", generation, "absent", "false"}); err != nil || got != tc.want {
			t.Fatal(got, err)
		}
	}
}

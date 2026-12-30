package podman

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckVersion(t *testing.T) {
	for _, tc := range []struct {
		version string
		err     error
		want    string
	}{
		{"4.9.2", nil, "4.9.2 is too old. Upgrade the Podman engine to 4.9.3"},
		{"4.3.11", nil, "too old"},
		{"4.9.3\n", nil, ""},
		{"4.9.4-rhel", nil, ""},
		{"4.10.0", nil, ""},
		{"5.0.0-dev", nil, ""},
		{"", nil, "could not read"},
		{"4.9", nil, "could not read"},
		{"4.9.3\n5.0.0", nil, "could not read"},
		{"4.9.3junk", nil, "could not read"},
		{"4.9.3", errors.New("offline"), "could not query"},
	} {
		e := engine{answers: map[string]reply{"version --format {{.Server.Version}}": {tc.version, tc.err}}}
		err := CheckVersion(t.Context(), &e)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %q", tc.version, err, tc.want)
		}
	}
}

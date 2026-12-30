package gitversion

import "testing"

func TestAtLeast(t *testing.T) {
	for version, want := range map[string]bool{
		"git version 2.33.9\n":                 false,
		"git version 2.34\n":                   true,
		"git version 2.34.0\n":                 true,
		"git version 3.0.0\n":                  true,
		"git version 2.39.5 (Apple Git-154)\n": true,
		"git version 1.99.9\n":                 false,
		"git version 2.34vendor":               false,
		"git version 2.34 vendor":              true,
		"git version 2.34":                     true,
		"git version 2.34.0.windows.1":         true,
		"git version 999999999999999999999.0":  false,
		"git version 3.999999999999999999999":  false,
		"unknown version":                      false,
	} {
		if got := AtLeast([]byte(version), 2, 34); got != want {
			t.Errorf("AtLeast(%q, 2, 34) = %t, want %t", version, got, want)
		}
	}
}

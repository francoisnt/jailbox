package configapi_test

import (
	"slices"
	"testing"

	"github.com/francoisnt/jailbox/internal/configapi"
)

func TestDeclarations(t *testing.T) {
	if !slices.Contains(configapi.Defaults, "EPHEMERAL_HOME=false") {
		t.Fatal("lost persistent home default")
	}
	for _, k := range []configapi.Key{
		{Name: "DEV_IMAGE", Type: "array", Namespace: "machine"},
		{Name: "DEV_IMAGE", Type: "scalar", Namespace: "frontend"},
		{Name: "EGRESS_ALLOW_0", Type: "scalar", Namespace: "machine"},
		{Name: "invalid", Type: "scalar", Namespace: "machine"},
		{Name: "BAD_TYPE", Type: "other", Namespace: "machine"},
	} {
		s := configapi.Public
		s.Keys = append(slices.Clone(s.Keys), k)
		if err := s.Validate(); err == nil {
			t.Errorf("accepted %+v", k)
		}
	}
	for _, cmd := range []configapi.Command{{Name: "up", Help: "duplicate"}, {Name: "sample"}, {Name: "$bad", Help: "invalid"}} {
		s := configapi.Public
		s.Jailcore = append(slices.Clone(s.Jailcore), cmd)
		if err := s.Validate(); err == nil {
			t.Errorf("accepted %+v", cmd)
		}
	}
	if !slices.Equal(configapi.Public.Results, []string{"applied", "review-again"}) {
		t.Fatal(configapi.Public.Results)
	}
}

// machine_inventory.py and replaced_project.py exercise these fixed formats against the actual CLI.
func TestFixedLayouts(t *testing.T) {
	for name, want := range map[string][]configapi.Field{
		"portal":        {{Name: "path", Type: "^/.+$"}},
		"project-check": {{Name: "state", Type: "ok|pending|confirm"}, {Name: "directory", Type: "opaque"}},
		"status":        {{Name: "state", Type: "running|stopped|absent"}},
		"config-schema": {{Name: "key", Type: "name"}, {Name: "type", Type: "scalar|array"}},
	} {
		if got := configapi.Public.Outputs[name].Fields; !slices.Equal(got, want) {
			t.Errorf("%s fields %v, want %v", name, got, want)
		}
	}
}

package compatibility

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

func TestDigestAcrossSurvivors(t *testing.T) {
	want := strings.Repeat("a", 64)
	s := snapshot{Containers: map[string]podman.Observation{"dev": {}, "proxy": {}}, Networks: map[string]podman.Observation{"net": {}, "net-internal": {}, "net-external": {}}}
	check := func() error { return s.CheckDigest(want, Names{Dev: "dev", Proxy: "proxy", Network: "net"}) }
	if err := check(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ value, reason string }{{"", "no configuration digest label"}, {want + "\n", "malformed"}, {strings.Repeat("f", 64), "different configuration"}, {want, ""}} {
		data, err := json.Marshal(map[string]any{"Labels": map[string]string{"jailbox.config-digest": tc.value}})
		if err != nil {
			t.Fatal(err)
		}
		s.Networks["net-external"] = podman.Observation{Data: data}
		s.Containers["proxy"] = podman.Observation{Data: []byte(`{"Config":` + string(data) + "}")}
		err = check()
		if tc.reason == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || strings.Count(err.Error(), tc.reason) != 2 {
			t.Fatal(err)
		}
	}
	for _, bad := range []podman.Observation{{Error: "failed"}, {Data: []byte("{}")}} {
		s.Containers["dev"] = bad
		if err := check(); err == nil {
			t.Fatal("accepted incomplete container inspection")
		}
	}
	delete(s.Containers, "dev")
	if err := check(); err == nil {
		t.Fatal("accepted missing observation")
	}
}

package compatibility

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

func TestHardeningRequiresExplicitFields(t *testing.T) {
	const fields = `"Name":"dev","Pod":"","EffectiveCaps":[],"BoundingCaps":[],"HostConfig":{"ReadonlyRootfs":true,"Privileged":false,"CapAdd":null,"Devices":[],"SecurityOpt":["no-new-privileges"],"PidMode":"","IpcMode":"private","UTSMode":"","NetworkMode":"bridge","Tmpfs":{"/tmp":"","/run":""}}`
	for _, tc := range []struct{ remove, want string }{
		{"", ""},
		{`"Privileged":false,`, "runtime hardening"},
		{`"CapAdd":null,`, "runtime hardening"},
		{`"Devices":[],`, "runtime hardening"},
		{`"BoundingCaps":[],`, "runtime hardening"},
		{`"SecurityOpt":["no-new-privileges"],`, "no-new-privileges"},
		{`"Pod":"",`, "namespace isolation"},
		{`"PidMode":"",`, "namespace isolation"},
		{`"IpcMode":"private",`, "namespace isolation"},
		{`"UTSMode":"",`, "namespace isolation"},
		{`"NetworkMode":"bridge",`, "namespace isolation"},
		{`,"Tmpfs":{"/tmp":"","/run":""}`, "tmpfs mount inventory"},
	} {
		var c podman.Container
		data := "{" + strings.Replace(fields, tc.remove, "", 1) + "}"
		if err := json.Unmarshal([]byte(data), &c); err != nil {
			t.Fatal(err)
		}
		err := hardening(&c)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("without %q: %v, want %q", tc.remove, err, tc.want)
		}
	}
}

func TestProxyLimits(t *testing.T) {
	fields := map[string]int64{"Memory": 134217728, "MemorySwap": 134217728, "PidsLimit": 256, "CpuPeriod": 100000, "CpuQuota": 200000}
	check := func(want bool) {
		t.Helper()
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		var h podman.HostConfig
		if err := json.Unmarshal(data, &h); err != nil {
			t.Fatal(err)
		}
		if proxyLimits(&h) != want {
			t.Fatalf("limits %s: want accepted=%t", data, want)
		}
	}
	check(true)
	for key, value := range fields {
		delete(fields, key)
		check(false)
		fields[key] = value + 1
		check(false)
		fields[key] = value
	}
}

func TestNetworkIdentityAcrossPodmanShapes(t *testing.T) {
	const name = "dev-net"
	id := strings.Repeat("a", 64)
	for _, tc := range []struct {
		label, endpoint, networkTime string
		running                      bool
		want                         string
	}{
		{"podman 4.9 name", name, "2026-01-01T12:00:00Z", true, ""},
		{"network id", id, "2026-01-01T12:00:00.000012345+01:00", true, ""},
		{"stopped omitted id", "", "2026-01-01T12:00:00Z", false, ""},
		{"running omitted id", "", "2026-01-01T12:00:00Z", true, "stopped attachment"},
		{"wrong id", strings.Repeat("b", 64), "2026-01-01T12:00:00Z", true, "attachment identity"},
		{"recreated", name, "2026-01-02T12:00:00.000001000Z", true, "was recreated"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			n := fmt.Sprintf(`{"name":%q,"id":%q,"created":%q}`, name, id, tc.networkTime)
			status := "exited"
			if tc.running {
				status = "running"
			}
			c := fmt.Sprintf(`{"Name":"dev","Created":"2026-01-02T12:00:00Z","State":{"Running":%t,"Status":%q},"NetworkSettings":{"Networks":{%q:{"NetworkID":%q}}}}`, tc.running, status, name, tc.endpoint)
			state := snapshot{Networks: map[string]podman.Observation{name: {Data: json.RawMessage(n)}}}
			dev, err := podman.Decode[podman.Container](podman.Observation{Data: json.RawMessage(c)})
			if err != nil {
				t.Fatal(err)
			}
			err = attachments(dev, state, []string{name}, "")
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestSSHMountAncestorPreservesDotSegments(t *testing.T) {
	got := parent("/state/link/../jailbox/ssh-generation")
	want := []string{"/state/link/../jailbox", "/state/link/..", "/state/link", "/state", "/"}
	for _, path := range want {
		if got != path {
			t.Fatalf("got %q, want %q", got, path)
		}
		got = parent(got)
	}
}

type membershipEngine string

func (e membershipEngine) Output(_ context.Context, args ...string) ([]byte, error) {
	if strings.Join(args, " ") != "ps -a --format json --filter network=internal --filter network=external" {
		return nil, errors.New("did not scope the membership query to both networks")
	}
	return []byte(e), nil
}

func TestReadNetworkMembershipTogether(t *testing.T) {
	names := []string{"internal", "external"}
	data := `[{"Names":["proxy"],"Networks":["internal","external"]},{"Names":["foreign"],"Networks":["external"],"State":"exited"}]`
	got, err := networkMembers(t.Context(), membershipEngine(data), names)
	if err != nil || strings.Join(got["internal"], ",") != "proxy" || strings.Join(got["external"], ",") != "proxy,foreign" {
		t.Fatalf("network members: %+v, %v", got, err)
	}
	for _, bad := range []string{`null`, `[{"Names":["foreign"]}]`, `[{"Names":["foreign"],"Networks":["other"]}]`} {
		if _, err := networkMembers(t.Context(), membershipEngine(bad), names); err == nil {
			t.Fatalf("accepted unobservable network membership: %s", bad)
		}
	}
}

func TestMembershipFailureOnlyRefusesPresentNetworks(t *testing.T) {
	state := snapshot{Networks: map[string]podman.Observation{
		"net": {}, "net-internal": {}, "net-external": {},
	}}
	names := Names{Dev: "dev", Proxy: "proxy", Network: "net"}
	if _, err := networkPolicy(state, names); err != nil {
		t.Fatal(err)
	}
	state.Networks["net"] = podman.Observation{Data: json.RawMessage(`{"name":"net","driver":"bridge","internal":false}`)}
	if _, err := networkPolicy(state, names); err == nil || err.Error() != "could not inspect members of network 'net'" {
		t.Fatalf("expected a failed membership check, got %v", err)
	}
	state.Members = map[string][]string{"net": nil}
	if _, err := networkPolicy(state, names); err != nil {
		t.Fatal(err)
	}
	state.Members["net"] = []string{"foreign"}
	if _, err := networkPolicy(state, names); err == nil || !strings.Contains(err.Error(), "unexpected container 'foreign'") {
		t.Fatalf("expected a foreign member refusal, got %v", err)
	}
}

func TestDevelopmentIdentity(t *testing.T) {
	for _, tc := range []struct {
		user, mode, uid, gid string
		valid                bool
	}{
		{"1002:1002", "private", "1002:0:1", "1002:0:1", true},
		{"1002:1002", "private", "0:0:65536", "0:0:65536", false},
		{"0:0", "private", "0:0:1", "0:0:1", false},
		{"1002:1003", "private", "1002:0:1", "1003:0:1", false},
		{"1002:1002", "host", "1002:0:1", "1002:0:1", false},
		{"1002:1002", "private", "1002:0:1", "1002:1:1", false},
		{"1002:1002", "private", "1002:0:1", "malformed", false},
	} {
		c := &podman.Container{
			Config: &podman.Config{User: tc.user},
			HostConfig: &podman.HostConfig{
				UsernsMode: tc.mode,
				IDMappings: &podman.IDMappings{UIDMap: []string{"0:1:1002", tc.uid}, GIDMap: []string{tc.gid}},
			},
		}
		if err := developmentIdentity(c); (err == nil) != tc.valid {
			t.Errorf("identity %+v: got %v", tc, err)
		}
	}
}

func TestSSHPublication(t *testing.T) {
	valid := podman.PortBinding{HostIP: "127.0.0.1", HostPort: "62000"}
	for _, tc := range []struct {
		name     string
		bindings map[string][]podman.PortBinding
		want     int
	}{
		{"valid", map[string][]podman.PortBinding{"2222/tcp": {valid}}, 62000},
		{"missing", nil, 0},
		{"wrong target", map[string][]podman.PortBinding{"2222/udp": {valid}}, 0},
		{"two bindings", map[string][]podman.PortBinding{"2222/tcp": {valid, valid}}, 0},
		{"extra target", map[string][]podman.PortBinding{"2222/tcp": {valid}, "80/tcp": {valid}}, 0},
		{"wildcard address", map[string][]podman.PortBinding{"2222/tcp": {{HostIP: "0.0.0.0", HostPort: "62000"}}}, 0},
		{"noncanonical port", map[string][]podman.PortBinding{"2222/tcp": {{HostIP: "127.0.0.1", HostPort: "062000"}}}, 0},
		{"privileged port", map[string][]podman.PortBinding{"2222/tcp": {{HostIP: "127.0.0.1", HostPort: "22"}}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &podman.Container{Name: "development", HostConfig: &podman.HostConfig{}}
			c.HostConfig.PortBindings.Value = tc.bindings
			got, err := sshPublication(c)
			if got != tc.want || (err != nil) != (tc.want == 0) {
				t.Fatalf("port = %d, %v, want %d", got, err, tc.want)
			}
		})
	}
}

func TestLifecycleState(t *testing.T) {
	for _, state := range []string{"running", "exited", "stopped", "created", "configured"} {
		if got, err := lifecycleState("dev", &podman.ContainerState{Status: state}); got != state || err != nil {
			t.Errorf("%s: %s %v", state, got, err)
		}
	}
	for _, state := range []string{"paused", "unknown", "usable:running"} {
		var refusal Refusal
		if got, err := lifecycleState("dev", &podman.ContainerState{Status: state}); got != "" || !errors.As(err, &refusal) || !strings.Contains(err.Error(), state) {
			t.Errorf("%s: %s %v", state, got, err)
		}
	}
	for _, state := range []*podman.ContainerState{nil, {}, {Status: "running\n"}, {Status: "running\taddress"}, {Status: "running\x00"}} {
		var refusal Refusal
		if got, err := lifecycleState("dev", state); got != "" || err == nil || errors.As(err, &refusal) {
			t.Errorf("%v: %s %v", state, got, err)
		}
	}
}

func TestProxyAttachments(t *testing.T) {
	const valid = `{"Name":"proxy","Created":"2026-01-02T00:00:00Z","State":{"Status":"running","Running":true},"NetworkSettings":{"Networks":{"inside":{"NetworkID":"inside","IPAddress":"10.0.0.2"},"outside":{"NetworkID":"outside"}}}}`
	for _, change := range []struct{ from, to string }{
		{"", ""}, {"10.0.0.2", "10.0.0.3"}, {`"inside":`, `"other":`}, {`"outside":`, `"extra":{},"outside":`}, {"2026-01-02T00:00:00Z", "invalid"}, {"failed inspection", ""},
	} {
		networks := []string{"inside", "outside"}
		state := snapshot{Networks: map[string]podman.Observation{}}
		for _, name := range networks {
			state.Networks[name] = podman.Observation{Data: []byte(fmt.Sprintf(`{"Name":%q,"ID":%q,"Created":"2026-01-01T00:00:00Z"}`, name, strings.Repeat("3", 64)))}
		}
		if change.from == "failed inspection" {
			state.Networks["inside"] = podman.Observation{Error: change.from}
		}
		c, err := podman.Decode[podman.Container](podman.Observation{Data: []byte(strings.Replace(valid, change.from, change.to, 1))})
		if err == nil {
			err = attachments(c, state, networks, "10.0.0.2")
		}
		if (err == nil) != (change.from == "") {
			t.Error(change, err)
		}
	}
}

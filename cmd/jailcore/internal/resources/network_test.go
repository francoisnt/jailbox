package resources

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podmantest"
)

func TestSubnetRetry(t *testing.T) {
	var diagnostics strings.Builder
	attempts := 0
	o := operations{diagnostic: &diagnostics, engine: podmantest.Engine{Run: func(...string) ([]byte, error) {
		attempts++
		if attempts < 4 {
			return nil, &exec.ExitError{Stderr: []byte("subnet already in use")}
		}
		return nil, nil
	}}}
	if err := o.InternalNetwork(t.Context(), Network{Name: "private", Label: "label"}, "abcdef123456"); err != nil || attempts != 4 || diagnostics.Len() != 0 {
		t.Fatal(err, attempts, diagnostics.String())
	}
}

func TestSubnets(t *testing.T) {
	seen := map[string]bool{}
	var diagnostics strings.Builder
	o := operations{diagnostic: &diagnostics, engine: podmantest.Engine{Run: func(args ...string) ([]byte, error) {
		if !slices.Equal(args[:5], []string{"network", "create", "--internal", "--disable-dns", "--subnet"}) || seen[args[5]] || !strings.HasPrefix(args[5], "10.240.") || !strings.HasSuffix(args[5], ".0/24") {
			t.Fatal(args)
		}
		seen[args[5]] = true
		if len(seen) < 20 {
			return nil, &exec.ExitError{Stderr: []byte("subnet already in use")}
		}
		return nil, &exec.ExitError{Stderr: []byte("engine permission denied")}
	}}}
	err := o.InternalNetwork(t.Context(), Network{Name: "private", Label: "label"}, "abcdef123456")
	if err == nil || !strings.Contains(err.Error(), "tried 20 subnet candidates") || len(seen) != 20 || diagnostics.String() != "engine permission denied" {
		t.Fatalf("network creation: %v %q", err, diagnostics.String())
	}
	const valid = `[{"Name":"private","Subnets":[{"Subnet":"10.240.57.0/24"}]}]`
	for _, tc := range []struct {
		reply string
		err   error
		want  string
	}{
		{valid, nil, "10.240.57.0/24"}, {valid, errors.New("partial inspection"), ""}, {"", nil, ""}, {`[{"Name":"private"}]`, nil, ""}, {strings.Replace(valid, "240", "0", 1), nil, ""},
	} {
		o.engine = podmantest.Engine{Run: func(...string) ([]byte, error) { return []byte(tc.reply), tc.err }}
		got, err := o.Subnet(t.Context(), "private")
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("subnet from %q: %q %v", tc.reply, got, err)
		}
	}
	if ip, err := ProxyIP(t.Context(), "10.240.57.0/24"); err != nil || ip != "10.240.57.2" {
		t.Fatal(ip, err)
	}
}

func TestProxyPolicy(t *testing.T) {
	dir := t.TempDir()
	filter, conf := dir+"/filter", dir+"/conf"
	render := func(write bool, hosts ...string) error {
		return (ProxyFiles{filter, conf, "10.240.57.0/24", hosts}).apply(write)
	}
	if err := render(true, "stale"); err != nil {
		t.Fatal(err)
	}
	if err := render(true, "example.com", "api.example.com", "example.com"); err != nil {
		t.Fatal(err)
	}
	const patterns = "^api\\.example\\.com$\n\\.api\\.example\\.com$\n^example\\.com$\n\\.example\\.com$\n"
	content, err := os.ReadFile(conf)
	if err != nil || !strings.HasPrefix(string(content), "Port 8888\n") || strings.Count(string(content), "Port 8888\n") != 1 || !strings.Contains(string(content), "FilterDefaultDeny Yes") || !strings.HasSuffix(string(content), "Allow 10.240.57.0/24\n") || !matches(filter, patterns) {
		t.Fatalf("proxy config %q, %v", content, err)
	}
	if err := render(false, "api.example.com", "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := render(false, "different.example.com"); err == nil || !matches(filter, patterns) {
		t.Fatal("changed policy accepted or live files rewritten")
	}
	if err := os.Chmod(filter, 0664); err != nil {
		t.Fatal(err)
	}
	if err := render(false, "api.example.com", "example.com"); err == nil {
		t.Fatal("writable file accepted")
	}
	if err := os.Remove(filter); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(conf, filter); err != nil {
		t.Fatal(err)
	}
	if err := render(true, "host"); err == nil || !matches(conf, string(content)) {
		t.Fatal("followed filter link")
	}
	if deniedHost([]string{"JAILBOX-EGRESS-DENIED-0.INVALID"}) != "jailbox-egress-denied-1.invalid" {
		t.Fatal("denied probe could match policy")
	}
}

func TestProxyReadiness(t *testing.T) {
	if probeResult("route-ok\ndenied\n", nil) != nil {
		t.Fatal("rejected complete reply")
	}
	for _, data := range []string{"", "denied\n", "route-ok\n", "route-ok\nallowlist-failed\n", "route-ok\ndenied\nextra"} {
		if probeResult(data, nil) == nil {
			t.Errorf("accepted %q", data)
		}
	}
	if probeResult("route-ok\ndenied\n", io.ErrUnexpectedEOF) == nil {
		t.Fatal("accepted failed command")
	}
}

func TestEmptyProxyConfiguration(t *testing.T) {
	saved := proxyConfig
	defer func() { proxyConfig = saved }()
	proxyConfig = ""
	dir := t.TempDir()
	p := ProxyFiles{dir + "/filter", dir + "/conf", "10.240.57.0/24", []string{"example.com"}}
	for _, err := range []error{p.Write(t.Context()), p.Check(t.Context())} {
		if _, ok := err.(LocalProblem); !ok {
			t.Fatal(err)
		}
	}
}

func TestProxyPolicyRefusal(t *testing.T) {
	dir := t.TempDir()
	p := ProxyFiles{dir + "/filter", dir + "/conf", "10.240.57.0/24", []string{"example.com"}}
	check := func(want error) {
		t.Helper()
		got := p.Check(t.Context())
		if got != want {
			t.Fatalf("got %T %v want %T %v", got, got, want, want)
		}
	}
	check(compatibility.Refusal("unsafe proxy configuration files"))
	if err := p.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	check(nil)
	p.Hosts[0] = "other.example.com"
	check(compatibility.Refusal("proxy configuration differs from requested policy"))
}

func TestProxyArguments(t *testing.T) {
	got := Proxy{
		Name: "proxy", Label: "digest", External: "outside", Internal: "inside", IP: "10.240.1.2",
		Files: ProxyFiles{Filter: "/filter", Conf: "/conf"}, Image: "image",
	}.arguments()
	want := []string{
		"--name", "proxy", "--label", "digest",
		"--network", "outside", "--network", "inside:ip=10.240.1.2",
		"--user", "tinyproxy", "--read-only",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev", "--tmpfs", "/run:rw,noexec,nosuid,nodev",
		"--cap-drop=ALL", "--security-opt=no-new-privileges",
		"-v", "/filter:/etc/tinyproxy/filter:ro,Z", "-v", "/conf:/etc/tinyproxy/tinyproxy.conf:ro,Z", "image",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("proxy arguments %q", got)
	}
}

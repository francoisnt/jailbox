package resources

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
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
	const patterns = "^http://api\\.example\\.com(/|$)\n^api\\.example\\.com:443$\n^http://example\\.com(/|$)\n^example\\.com:443$\n"
	content, err := os.ReadFile(conf)
	if err != nil || !matches(filter, patterns) {
		t.Fatalf("proxy config %q, %v", content, err)
	}
	for _, line := range []string{"Port 8888", "Listen 10.240.57.2", "FilterDefaultDeny Yes", "FilterURLs Yes", "FilterType ere", "ConnectPort 443", "MaxClients 64", "Allow 10.240.57.0/24"} {
		key, _, _ := strings.Cut(line, " ")
		if !slices.Contains(strings.Split(string(content), "\n"), line) || strings.Count("\n"+string(content), "\n"+key+" ") != 1 {
			t.Fatalf("expected only %q in %q", line, content)
		}
	}
	if err := render(false, "api.example.com", "example.com"); err != nil {
		t.Fatal(err)
	}
	if err := render(false, "different.example.com"); err == nil || !matches(filter, patterns) {
		t.Fatal("changed policy accepted or live files rewritten")
	}
	if err := os.WriteFile(conf, append(content, []byte("Listen 0.0.0.0\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	if err := render(false, "api.example.com", "example.com"); err == nil {
		t.Fatal("extra listener accepted")
	}
	if err := os.WriteFile(conf, content, 0644); err != nil {
		t.Fatal(err)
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
	if deniedHost([]string{"JAILBOX-EGRESS-DENIED-0.INVALID", "*.jailbox-egress-denied-1.invalid"}) != "jailbox-egress-denied-2.invalid" {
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
	var refusal compatibility.Refusal
	if err := probeResult("route-ok\nprobe-failed\n", nil); !errors.As(err, &refusal) || !strings.Contains(err.Error(), "retry") {
		t.Fatalf("expected a refusal with retry advice: %v", err)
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
		"--memory=134217728", "--memory-swap=134217728", "--cpus=2", "--pids-limit=256",
		"--cap-drop=ALL", "--security-opt=no-new-privileges",
		"-v", "/filter:/etc/tinyproxy/filter:ro,Z", "-v", "/conf:/etc/tinyproxy/tinyproxy.conf:ro,Z", "image",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("proxy arguments %q", got)
	}
}

func TestProxyTargets(t *testing.T) {
	dir := t.TempDir()
	p := ProxyFiles{dir + "/filter", dir + "/conf", "10.240.57.0/24", []string{"exact.test", "*.wild.test", "*." + strings.Repeat("x.", 126) + "x"}}
	if err := p.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p.Filter)
	if err != nil {
		t.Fatal(err)
	}
	// Go uses RE2 syntax and Unicode case folding. For these ASCII targets
	// test the common POSIX ERE subset with tinyproxy's case/newline flags.
	// Only existence matters, not leftmost-first vs leftmost-longest.
	var patterns []*regexp.Regexp
	for line := range strings.Lines(string(data)) {
		if len(line) >= 512 || strings.ContainsAny(strings.TrimSuffix(line, "\n"), " \t#") {
			t.Fatalf("tinyproxy would truncate %q", line)
		}
		patterns = append(patterns, regexp.MustCompile("(?im)"+strings.TrimSuffix(line, "\n")))
	}
	for _, test := range []struct {
		target string
		allow  bool
	}{
		{"http://exact.test", true}, {"HTTP://EXACT.test/path?@other.test", true},
		{"exact.test:443", true}, {"http://wild.test/", true}, {"wild.test:443", true},
		{"http://a.B-2.wild.TEST/", true}, {"a.b.wild.test:443", true},
		{"http://a.exact.test/", false}, {"a.exact.test:443", false},
		{"http://notwild.test/", false}, {"notwild.test:443", false},
		{"http://wild.test.other/", false}, {"wildXtest:443", false},
		{"http://.wild.test/", false}, {"http://a..wild.test/", false},
		{"http://-a.wild.test/", false}, {"http://a-.wild.test/", false},
		{"http://" + strings.Repeat("a", 64) + ".wild.test/", false},
		{"http://exact.test:80/", false}, {"http://exact.test:080/", false},
		{"http://exact.test:8080/", false}, {"http://wild.test:443/", false},
		{"wild.test:80", false}, {"exact.test:443/", false}, {"exact.test", false},
		{"https://exact.test/", false}, {"http://127.0.0.1/", false}, {"[::1]:443", false},
		{"http://other.test/http://exact.test/", false}, {"http://other.test/.wild.test/", false},
		{"http://exact.test?@other.test/", false}, {"http://exact.test#@other.test/", false},
		{"http://exact.test:80@other.test/", false}, {"http://user@exact.test/", false},
		{"http://a@other.wild.test/", false}, {"user@a.wild.test:443", false},
		{"exact.test:443@other.test:443", false}, {"http://evil:81.wild.test/", false},
	} {
		if slices.ContainsFunc(patterns, func(r *regexp.Regexp) bool { return r.MatchString(test.target) }) != test.allow {
			t.Errorf("%q: want allowed=%t", test.target, test.allow)
		}
	}
}

func TestProxyDestinations(t *testing.T) {
	dir := t.TempDir()
	p := ProxyFiles{dir + "/filter", dir + "/conf", "10.240.57.0/24", []string{"Exact.test", "*.wild.test", "wild.test", "*.wild.test"}}
	if err := p.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p.Conf)
	if err != nil {
		t.Fatal(err)
	}
	const rules = `Upstream http 127.0.0.1:1
Upstream none "wild.test"
Upstream none ".wild.test"
Upstream none "Exact.test"
Upstream none "wild.test"
`
	if !strings.HasSuffix(string(data), rules) || strings.Count(string(data), "Upstream ") != 5 {
		t.Fatalf("unexpected destination rules: %s", data)
	}
	if err := os.WriteFile(p.Conf, []byte(strings.TrimSuffix(string(data), rules)), 0644); err != nil {
		t.Fatal(err)
	}
	if err := p.Check(t.Context()); err == nil {
		t.Fatal("accepted missing destination rules")
	}
}

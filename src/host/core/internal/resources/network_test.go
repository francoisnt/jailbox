package resources

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/host/core/internal/podmantest"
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
	if err := o.internal(t.Context(), "private", "abcdef123456", "label"); err != nil || attempts != 4 || diagnostics.Len() != 0 {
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
	err := o.internal(t.Context(), "private", "abcdef123456", "label")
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
		got, err := o.subnet(t.Context(), "private")
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("subnet from %q: %q %v", tc.reply, got, err)
		}
	}
	var out strings.Builder
	o.out = &out
	if err := o.network(t.Context(), "dev", "proxy-ip", []string{"10.240.57.0/24"}); err != nil || out.String() != "10.240.57.2\n" {
		t.Fatal(out.String(), err)
	}
}

func TestProxyPolicy(t *testing.T) {
	dir := t.TempDir()
	filter, conf := dir+"/filter", dir+"/conf"
	template := "../../../../container/tinyproxy/tinyproxy.conf"
	render := func(write bool, hosts ...string) error {
		return proxyFiles(write, template, filter, conf, "10.240.57.0/24", hosts)
	}
	if err := render(true, "stale"); err != nil {
		t.Fatal(err)
	}
	if err := render(true, "example.com", "api.example.com", "example.com"); err != nil {
		t.Fatal(err)
	}
	const patterns = "^api\\.example\\.com$\n\\.api\\.example\\.com$\n^example\\.com$\n\\.example\\.com$\n"
	content, err := os.ReadFile(conf)
	if err != nil || !strings.Contains(string(content), "FilterDefaultDeny Yes") || !strings.HasSuffix(string(content), "Allow 10.240.57.0/24\n") || !matches(filter, patterns) {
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
	if err := proxyFiles(true, dir+"/missing", filter, conf, "10.240.57.0/24", []string{"host"}); err == nil {
		t.Fatal("ignored unreadable proxy template")
	}
	if deniedHost([]string{"JAILBOX-EGRESS-DENIED-0.INVALID"}) != "jailbox-egress-denied-1.invalid" {
		t.Fatal("denied probe could match policy")
	}
}

func TestProxyReadiness(t *testing.T) {
	if probeResult("route-ok\ndenied\n", nil) != "ok" {
		t.Fatal("rejected complete reply")
	}
	for _, data := range []string{"", "denied\n", "route-ok\n", "route-ok\nallowlist-failed\n", "route-ok\ndenied\nextra"} {
		if probeResult(data, nil) == "ok" {
			t.Errorf("accepted %q", data)
		}
	}
	if probeResult("route-ok\ndenied\n", io.ErrUnexpectedEOF) == "ok" {
		t.Fatal("accepted failed command")
	}
}

func TestProxyInstallationFailure(t *testing.T) {
	dir := t.TempDir()
	args := []string{dir + "/template", dir + "/filter", dir + "/conf", "10.240.57.0/24", "example.com"}
	var reply strings.Builder
	o := operations{out: &reply}
	check := func(want string) {
		t.Helper()
		reply.Reset()
		if err := o.network(t.Context(), "dev", "proxy-check", args); err != nil || !strings.HasPrefix(reply.String(), want) {
			t.Fatalf("expected %s, got %s, %v", want, reply.String(), err)
		}
	}
	check("local ")
	writeFixture(t, args[0], "", 0600)
	check("local ")
	writeFixture(t, args[0], "FilterDefaultDeny Yes\n", 0600)
	check("refuse unsafe proxy configuration files")
	if err := o.network(t.Context(), "dev", "proxy-files", args); err != nil {
		t.Fatal(err)
	}
	check("ok")
	args[4] = "other.example.com"
	check("refuse proxy configuration differs")
}

func TestProxyArguments(t *testing.T) {
	got := proxyArguments("proxy", "digest", "outside", "inside", "10.240.1.2", "/filter", "/conf", "image")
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

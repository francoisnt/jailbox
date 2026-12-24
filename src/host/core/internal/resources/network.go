package resources

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/compatibility"
	"github.com/francoisnt/jailbox/host/core/internal/fault"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/internal/readiness"
)

var hashPattern = regexp.MustCompile("^[0-9a-f]{12}$")

func (o operations) internal(ctx context.Context, name, hash, label string) error {
	if !hashPattern.MatchString(hash) {
		return errors.New("port offset requires a 12-character project hash")
	}
	seed, _ := strconv.ParseUint(hash[:8], 16, 32)
	// Stride 7 visits distinct candidates in the 200-subnet pool.
	return fault.Do("internal-network", func() error {
		var err error
		// A subnet collision is routine. Report only the final failed attempt.
		var diagnostic bytes.Buffer
		for attempt := 0; attempt < 20; attempt++ {
			subnet := fmt.Sprintf("10.240.%d.0/24", 1+(int(seed%16383)+attempt*7)%200)
			diagnostic.Reset()
			err = o.engine.Stream(ctx, nil, &diagnostic, "network", "create", "--internal", "--disable-dns", "--subnet", subnet, "--label", label, name)
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		_, _ = o.diagnostic.Write(diagnostic.Bytes())
		return fmt.Errorf("could not create internal network %s (tried 20 subnet candidates in 10.240.0.0/16): %w", name, err)
	})
}
func (o operations) subnet(ctx context.Context, name string) (string, error) {
	n, err := podman.Decode[podman.Network](podman.Inspect(ctx, o.engine, o.diagnostic, "network", name)[name])
	if err != nil || n == nil || len(n.Subnets) != 1 || !compatibility.ValidInternalSubnet(n.Subnets[0].Subnet) {
		return "", fmt.Errorf("could not determine subnet of internal network %s", name)
	}
	return n.Subnets[0].Subnet, nil
}

func validURL(url string) bool {
	address, err := netip.ParseAddrPort(strings.TrimPrefix(url, "http://"))
	return err == nil && address.Addr().Is4() && address.Port() == 8888 && url == "http://"+address.String()
}
func allowlist(hosts []string) []string {
	hosts = slices.Clone(hosts)
	slices.Sort(hosts)
	return slices.Compact(hosts)
}
func deniedHost(hosts []string) string {
	for i := 0; ; i++ {
		candidate := fmt.Sprintf("jailbox-egress-denied-%d.invalid", i)
		if !slices.ContainsFunc(hosts, func(host string) bool { return strings.HasSuffix("."+candidate, "."+strings.ToLower(host)) }) {
			return candidate
		}
	}
}

var errProxyTemplate = errors.New("could not read or render expected proxy configuration; repair the jailbox installation before retrying")

func proxyFiles(write bool, template, filter, conf, subnet string, hosts []string) error {
	if !compatibility.ValidInternalSubnet(subnet) || len(hosts) == 0 {
		return invalid
	}
	content, err := localPayload(template)
	if err != nil || len(content) == 0 {
		return errProxyTemplate
	}
	expected := string(content) + "\n# Rendered at launch: only the internal jailbox network may use the proxy.\nAllow " + subnet + "\n"
	var patterns strings.Builder
	// Two expressions per host for musl's POSIX ERE implementation.
	for _, host := range allowlist(hosts) {
		escaped := strings.ReplaceAll(host, ".", `\.`)
		fmt.Fprintf(&patterns, "^%s$\n\\.%s$\n", escaped, escaped)
	}
	if !write {
		if !safeFile(filter, 0644, false) || !safeFile(conf, 0644, false) {
			return errors.New("unsafe proxy configuration files")
		}
		if !matches(filter, patterns.String()) || !matches(conf, expected) {
			return errors.New("proxy configuration differs from requested policy")
		}
		return nil
	}
	for _, f := range []struct{ path, text, role string }{{filter, patterns.String(), "proxy-filter-permissions"}, {conf, expected, "proxy-config-permissions"}} {
		err := fault.Do(f.role, func() error {
			if info, err := os.Lstat(f.path); !errors.Is(err, os.ErrNotExist) && (err != nil || !info.Mode().IsRegular()) {
				return errors.New("unsafe proxy configuration path")
			}
			if err := os.WriteFile(f.path, []byte(f.text), 0600); err != nil {
				return err
			}
			return os.Chmod(f.path, 0644)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func proxyArguments(name, label, external, internal, ip, filter, conf, image string) []string {
	return []string{"--name", name, "--label", label, "--network", external, "--network", internal + ":ip=" + ip,
		"--user", "tinyproxy", "--read-only", "--tmpfs", "/tmp:rw,noexec,nosuid,nodev", "--tmpfs", "/run:rw,noexec,nosuid,nodev",
		"--cap-drop=ALL", "--security-opt=no-new-privileges",
		"-v", filter + ":/etc/tinyproxy/filter:ro,Z", "-v", conf + ":/etc/tinyproxy/tinyproxy.conf:ro,Z", image}
}

func localPayload(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("missing local file %s", path)
	}
	return os.ReadFile(path)
}

func (o operations) proxyReady(ctx context.Context, a []string) (string, error) {
	checks, gateway, proxy, url := a[0], a[1], a[2], a[3]
	if ip, err := netip.ParseAddr(gateway); err != nil || !ip.Is4() {
		return "refuse proxy external gateway is missing or invalid", nil
	}
	if !validURL(url) {
		return "", invalid
	}
	script, err := localPayload(checks + "/proxy-readiness.sh")
	route, routeErr := localPayload(checks + "/proxy-route.awk")
	if err != nil || routeErr != nil || len(script) == 0 || len(route) == 0 {
		return "local could not read local proxy validation payload; repair the jailbox installation before retrying", nil
	}
	ip := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), ":8888")
	cmd := exec.CommandContext(ctx, "podman", "exec", "-i", "-e", "EXPECTED_GATEWAY="+gateway, proxy, "sh", "-c", strings.TrimRight(string(script), "\n"), "sh", ip, deniedHost(a[4:]))
	cmd.Stdin = bytes.NewReader(route)
	cmd.Stderr = os.Stderr
	reply := readiness.Buffer{Limit: readiness.OutputLimit}
	cmd.Stdout = &reply
	err = o.execute(cmd)
	if reply.Extra {
		return "refuse proxy readiness probe failed", nil
	}
	return probeResult(string(reply.Bytes()), err), nil
}
func probeResult(data string, err error) string {
	if !strings.HasPrefix(data, "route-ok\n") {
		return "refuse proxy external default route is not ready"
	}
	if err == nil {
		switch data {
		case "route-ok\ndenied\n":
			return "ok"
		case "route-ok\nallowlist-failed\n":
			return "refuse proxy did not demonstrate allowlist denial"
		}
	}
	return "refuse proxy readiness probe failed"
}

func (o operations) network(ctx context.Context, release, op string, a []string) error {
	var result string
	var err error
	switch {
	case op == "internal-network" && len(a) == 3:
		return o.internal(ctx, a[0], a[1], a[2])
	case op == "subnet" && len(a) == 1:
		result, err = o.subnet(ctx, a[0])
	case op == "proxy-ip" && len(a) == 1 && compatibility.ValidInternalSubnet(a[0]):
		result = strings.TrimSuffix(a[0], "0/24") + "2"
	case op == "proxy-run" && len(a) > 8:
		fmt.Fprintf(o.out, "🔒 Starting egress proxy (%d allowed hosts)...\n", len(allowlist(a[8:])))
		args := proxyArguments(a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7])
		return o.mutate(ctx, "proxy-container", append([]string{"run", "-d"}, args...)...)
	case (op == "proxy-files" || op == "proxy-check") && len(a) >= 5:
		err = proxyFiles(op == "proxy-files", a[0], a[1], a[2], a[3], a[4:])
		if op == "proxy-files" {
			return err
		}
		result = "ok"
		if errors.Is(err, errProxyTemplate) {
			result = "local " + err.Error()
			err = nil
		} else if err != nil {
			result = "refuse " + err.Error()
			err = nil
		}
	case op == "proxy-ready" && len(a) >= 5:
		result, err = o.proxyReady(ctx, a)
	case op == "egress" && len(a) >= 6:
		result, err = o.egress(ctx, release, a)
	default:
		return invalid
	}
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(o.out, result)
	return err
}

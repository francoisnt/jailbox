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

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/readiness"
)

var hashPattern = regexp.MustCompile("^[0-9a-f]{12}$")

func (o operations) InternalNetwork(ctx context.Context, n Network, hash string) error {
	name, label := n.Name, n.Label
	if err := ctx.Err(); err != nil {
		return err
	}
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

func (o operations) Subnet(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	n, err := podman.Decode[podman.Network](podman.Inspect(ctx, o.engine, o.diagnostic, "network", name)[name])
	if err != nil || n == nil || len(n.Subnets) != 1 || !compatibility.ValidInternalSubnet(n.Subnets[0].Subnet) {
		return "", fmt.Errorf("could not determine subnet of internal network %s", name)
	}
	return n.Subnets[0].Subnet, nil
}

func validURL(url string) bool {
	address, err := netip.ParseAddrPort(strings.TrimPrefix(url, "http://"))
	return err == nil && address.Addr().Is4() && url == "http://"+address.Addr().String()+":"+configapi.ProxyPort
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

func (p ProxyFiles) apply(write bool) error {
	template, filter, conf, subnet, hosts := p.Template, p.Filter, p.Conf, p.Subnet, p.Hosts
	if !compatibility.ValidInternalSubnet(subnet) || len(hosts) == 0 {
		return invalid
	}
	content, err := localPayload(template)
	if err != nil || len(content) == 0 {
		return errProxyTemplate
	}
	expected := "Port " + configapi.ProxyPort + "\n" + string(content) + "\n# Rendered at launch: only the internal jailbox network may use the proxy.\nAllow " + subnet + "\n"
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

func (p Proxy) arguments() []string {
	name, label, external, internal, ip, filter, conf, image := p.Name, p.Label, p.External, p.Internal, p.IP, p.Filter, p.Conf, p.Image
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

type ProxyProbe struct {
	Gateway, Name, URL string
	Hosts              []string
}

func (o operations) ProxyReady(ctx context.Context, release string, p ProxyProbe) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	gateway, proxy, url := p.Gateway, p.Name, p.URL
	if ip, err := netip.ParseAddr(gateway); err != nil || !ip.Is4() {
		return compatibility.Refusal("proxy external gateway is missing or invalid")
	}
	if !validURL(url) {
		return invalid
	}
	ip := strings.TrimSuffix(strings.TrimPrefix(url, "http://"), ":"+configapi.ProxyPort)
	cmd := exec.CommandContext(ctx, "podman", "exec", proxy, "/usr/local/lib/jailbox/jailbox-container", release, "proxy-ready", gateway, ip, deniedHost(p.Hosts))
	cmd.Stderr = os.Stderr
	reply := readiness.Buffer{Limit: readiness.OutputLimit}
	cmd.Stdout = &reply
	err := o.execute(cmd)
	if reply.Extra {
		return compatibility.Refusal("proxy readiness probe failed")
	}
	return probeResult(string(reply.Bytes()), err)
}

func probeResult(data string, err error) error {
	if !strings.HasPrefix(data, "route-ok\n") {
		return compatibility.Refusal("proxy external default route is not ready")
	}
	if err == nil {
		switch data {
		case "route-ok\ndenied\n":
			return nil
		case "route-ok\nallowlist-failed\n":
			return compatibility.Refusal("proxy did not demonstrate allowlist denial")
		}
	}
	return compatibility.Refusal("proxy readiness probe failed")
}

func ProxyIP(ctx context.Context, subnet string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !compatibility.ValidInternalSubnet(subnet) {
		return "", invalid
	}
	return strings.TrimSuffix(subnet, "0/24") + "2", nil
}

type Proxy struct {
	Name, Label, External, Internal, IP, Filter, Conf, Image string
	Hosts                                                    []string
}

func (o operations) RunProxy(ctx context.Context, p Proxy) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(p.Hosts) == 0 {
		return invalid
	}
	fmt.Fprintf(o.out, "🔒 Starting egress proxy (%d allowed hosts)...\n", len(allowlist(p.Hosts)))
	return o.mutate(ctx, "proxy-container", append([]string{"run", "-d"}, p.arguments()...)...)
}

type ProxyFiles struct {
	Template, Filter, Conf, Subnet string
	Hosts                          []string
}

func (p ProxyFiles) Write(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.apply(true)
}

func (p ProxyFiles) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	err := p.apply(false)
	if errors.Is(err, errProxyTemplate) {
		return LocalProblem(err.Error())
	}
	if err != nil {
		return compatibility.Refusal(err.Error())
	}
	return nil
}

package resources

import (
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podmantest"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

func TestContainerArguments(t *testing.T) {
	label := "jailbox.config-digest=" + strings.Repeat("b", 64)
	c := Config{
		Name: "dev", Generation: "/state", Label: label, UID: "1001",
		Network: "private", Volume: "home", User: "jailbox", Port: "50222",
		Source: "/work tree", Remote: "/project", Writable: true,
		Limits: Limits{Memory: "4g", CPU: "2", PIDs: "256"},
	}
	want := []string{"--name", "dev", "--cidfile", "/state/container-id", "--http-proxy=false", "--env", "JAILBOX_SSH_PROXY_URL=", "--label", label,
		"--userns=keep-id:uid=1001,gid=1001", "--user", "1001:1001", "--network", "private", "--read-only", "--workdir=/", "--image-volume=ignore", "--no-healthcheck", "--stop-signal=SIGTERM",
		"--tmpfs", "/tmp:rw,size=512m", "--mount", "type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true",
		"-v", "/state/server:/run/jailbox-sshd:ro,Z", "-v", "/state/path-policy:/run/jailbox:ro,Z",
		"-v", "home:/home/jailbox", "-p", "127.0.0.1:50222:2222", "-v", "/work tree:/project:Z,rprivate",
		"--memory=4g", "--cpus=2", "--pids-limit=256", "--cap-drop=ALL", "--security-opt=no-new-privileges"}
	if got, err := c.Arguments(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("arguments %q, %v", got, err)
	}
	for _, change := range []func(*Config){
		func(c *Config) { c.Network = "" }, func(c *Config) { c.Generation = "" }, func(c *Config) { c.Port = "0" }, func(c *Config) { c.UID = "0" }, func(c *Config) { c.Label = "invalid" }, func(c *Config) { c.Overlays = []pathpolicy.Rule{{Class: pathpolicy.Review, Path: "bad"}} }, func(c *Config) { c.Proxy = "http://example.org:8888" },
	} {
		bad := c
		change(&bad)
		if _, err := bad.Arguments(); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	c.Writable = false
	c.Overlays = []pathpolicy.Rule{{Class: pathpolicy.Writable, Path: "app"}, {Class: pathpolicy.ReadOnly, Path: "app/bin"}, {Class: pathpolicy.Writable, Path: "app/bin/out"}}
	c.Hidden = []string{"-option/*[literal]", "dir,comma", "app/private"}
	c.Proxy = "http://10.240.32.2:8888"
	c.Limits = Limits{Memory: "1.5g", CPU: "0.5", PIDs: "1024"}
	want[6] = "JAILBOX_SSH_PROXY_URL=http://10.240.32.2:8888"
	want = append(want[:len(want)-6], "/work tree:/project:Z,ro,rprivate",
		"-v", "/work tree/app:/project/app:Z,rw,rprivate", "-v", "/work tree/app/bin:/project/app/bin:Z,ro,rprivate",
		"-v", "/work tree/app/bin/out:/project/app/bin/out:Z,rw,rprivate", "--security-opt", "mask=/project/-option/*[literal]:/project/dir,comma:/project/app/private",
		"--memory=1.5g", "--cpus=0.5", "--pids-limit=1024", "--cap-drop=ALL", "--security-opt=no-new-privileges")
	if got, err := c.Arguments(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("filtered arguments %q, %v", got, err)
	}
}

func TestLaunchFailure(t *testing.T) {
	dir := t.TempDir()
	config := Config{Name: "dev", Generation: dir, Label: "jailbox.config-digest=" + strings.Repeat("a", 64), UID: "1001", Network: "network", Volume: "home", User: "jailbox", Port: "50222", Source: "/work", Remote: "/project", Writable: true}
	image := "wrapper"
	called := false
	failure := errors.New("creation failed")
	o := operations{out: io.Discard, diagnostic: io.Discard, engine: podmantest.Engine{Run: func(args ...string) ([]byte, error) {
		called = true
		if args[0] != "run" || args[1] != "-d" || args[len(args)-1] != "wrapper" {
			t.Errorf("launch %q", args)
		}
		return []byte("container-id"), failure
	}}}
	if err := o.Launch(t.Context(), config, image); err == nil || called {
		t.Fatal("launched without credentials")
	}
	if err := os.Mkdir(dir+"/server", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/server/authorized_keys", []byte("key"), 0600); err != nil {
		t.Fatal(err)
	}
	image = ""
	if err := o.Launch(t.Context(), config, image); err == nil || called {
		t.Fatal("launched without image")
	}
	image = "wrapper"
	if err := o.Launch(t.Context(), config, image); !errors.Is(err, failure) || !called {
		t.Fatalf("creation error %v", err)
	}
}

func TestResourceChanges(t *testing.T) {
	failure := errors.New("mutation failed")
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		operation string
		run       func(context.Context, operations) error
		want      []string
	}{
		{"create-plain-network", func(ctx context.Context, o operations) error {
			return o.CreatePlainNetwork(ctx, Network{"net", "digest"})
		}, []string{"network", "create", "--label", "digest", "net"}},
		{"create-external-network", func(ctx context.Context, o operations) error {
			return o.CreateExternalNetwork(ctx, Network{"external", "digest"})
		}, []string{"network", "create", "--label", "digest", "external"}},
		{"start-proxy", func(ctx context.Context, o operations) error { return o.StartProxy(ctx, "proxy") }, []string{"start", "proxy"}},
		{"start-development", func(ctx context.Context, o operations) error { return o.StartDevelopment(ctx, "dev") }, []string{"start", "dev"}},
		{"restore-tag", func(ctx context.Context, o operations) error { return o.RestoreTag(ctx, Tag{"previous", "tag"}) }, []string{"image", "tag", "previous", "tag"}},
		{"remove-tag", func(ctx context.Context, o operations) error { return o.RemoveTag(ctx, Tag{"current", "tag"}) }, []string{"image", "untag", "current", "tag"}},
		{"rollback-remove", func(ctx context.Context, o operations) error {
			return o.RollbackRemove(ctx, inventory.Container("dev"))
		}, []string{"rm", "-f", "dev"}},
		{"rollback-remove", func(ctx context.Context, o operations) error { return o.RollbackRemove(ctx, inventory.Volume("home")) }, []string{"volume", "rm", "home"}},
		{"rollback-remove", func(ctx context.Context, o operations) error { return o.RollbackRemove(ctx, inventory.Network("net")) }, []string{"network", "rm", "net"}},
	} {
		var out strings.Builder
		calls := 0
		o := operations{out: &out, diagnostic: io.Discard, engine: podmantest.Engine{Run: func(args ...string) ([]byte, error) {
			calls++
			if !slices.Equal(args, tc.want) {
				t.Fatalf("%s: %q", tc.operation, args)
			}
			return []byte("partial"), failure
		}}}
		if err := tc.run(canceled, o); !errors.Is(err, context.Canceled) || calls != 0 {
			t.Fatal(tc.operation, err, calls)
		}
		if err := tc.run(t.Context(), o); !errors.Is(err, failure) || calls != 1 || out.String() != "partial" {
			t.Fatalf("%s: calls %d, output %q, error %v", tc.operation, calls, out.String(), err)
		}
	}
}

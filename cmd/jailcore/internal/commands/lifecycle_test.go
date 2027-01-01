package commands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/configuration"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	batch "github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/readiness"
)

func TestDeclarations(t *testing.T) {
	h := handlers()
	if err := checkHandlers(h); err != nil {
		t.Fatal(err)
	}
	h["up"] = handler{run: up}
	if checkHandlers(h) == nil {
		t.Fatal("accepted unclassified command")
	}
	h = handlers()
	h["unexpected"] = h["up"]
	if checkHandlers(h) == nil {
		t.Fatal("accepted extra handler")
	}
	delete(h, "up")
	if checkHandlers(h) == nil {
		t.Fatal("accepted substituted handler")
	}
	original := configapi.CoreCommands
	defer func() { configapi.CoreCommands = original }()
	configapi.CoreCommands = append(slices.Clone(original), "new")
	if checkHandlers(handlers()) == nil {
		t.Fatal("undeclared dispatch behavior")
	}
}

func TestDigestContext(t *testing.T) {
	original := configapi.ScalarKeys
	defer func() { configapi.ScalarKeys = original }()
	configapi.ScalarKeys = append(slices.Clone(original), "ADDED")
	names := configNames([]string{"JAILBOX_CONFIG_READONLY_PATHS_0=secret", "JAILBOX_CONFIG_UNKNOWN=secret", "JAILBOX_CONFIG_ADDED=secret", "JAILBOX_CONFIG_DEV_IMAGE=secret", "JAILBOX_CONFIG_EGRESS_ALLOW_0=secret"})
	first, _, _ := strings.Cut(names, "\n")
	if first != "Current invocation configuration names: JAILBOX_CONFIG_DEV_IMAGE, JAILBOX_CONFIG_ADDED, JAILBOX_CONFIG_EGRESS_ALLOW_0, JAILBOX_CONFIG_READONLY_PATHS_0" || strings.Contains(names, "secret") || !strings.Contains(configNames(nil), "no recognized") {
		t.Fatal(names)
	}
}

func TestLaunchPermissionInputs(t *testing.T) {
	for _, change := range []string{"project", "clone to directory"} {
		t.Run(change, func(t *testing.T) {
			l := fixtureLaunch(t, nil)
			t.Chdir(l.project)
			if err := os.Mkdir(l.project+"/.git", 0700); err != nil {
				t.Fatal(err)
			}
			if err := l.checkInputs(); err != nil {
				t.Fatal(err)
			}
			l.permissions.expected = l.permissions.verified
			switch change {
			case "project":
				l.project = t.TempDir()
			case "clone to directory":
				if err := os.Remove(l.project + "/.git"); err != nil {
					t.Fatal(err)
				}
			}
			if err := l.checkInputs(); err == nil {
				t.Fatal("accepted changed permissions")
			}
			l.permissions.expected = ""
			if err := l.checkInputs(); err == nil {
				t.Fatal("machine launch accepted a missing checkout")
			}
		})
	}
}

type engine struct {
	ports     bool
	absent    error
	present   map[string]bool
	fail      string
	mutations []string
}

func (e *engine) Output(ctx context.Context, args ...string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if slices.Equal(args, []string{"ps", "-a", "--format", "json"}) {
		e.ports = true
		return []byte(`[{"Ports":[{"host_port":1024,"range":64512}]}]`), nil
	}
	if slices.Equal(args, []string{"network", "inspect", "net"}) {
		return []byte(`[{"Name":"net","Subnets":[{"Subnet":"10.240.1.0/24"}]}]`), nil
	}
	if len(args) == 3 && args[1] == "exists" {
		if e.present[args[2]] {
			return nil, nil
		}
		return nil, e.absent
	}
	return nil, errors.New("unavailable inspection")
}

func (e *engine) Stream(ctx context.Context, _, _ io.Writer, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := args[len(args)-1]
	e.mutations = append(e.mutations, strings.Join(args, " "))
	if args[1] == "create" || args[0] == "run" {
		e.present[name] = true
	}
	if e.fail == name {
		return errors.New("injected failure")
	}
	if args[0] == "rm" || args[1] == "rm" {
		delete(e.present, name)
	}
	return nil
}

func fixtureLaunch(t *testing.T, e *engine) *launch {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if e != nil {
		// Podman reports absence with process status 1.
		e.absent = exec.Command("false").Run()
		if exit, ok := e.absent.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
			t.Fatal(e.absent)
		}
	}
	m := &machine{
		ctx: t.Context(), project: root, engine: e,
		paths: runtimePaths{dir: root + "/state", portal: root + "/portals/dev"},
		names: compatibility.Names{Dev: "dev", Proxy: "proxy", Home: "home", Network: "net"},
	}
	m.ops = resources.New(e, func(cmd *exec.Cmd) error { t.Fatalf("unexpected process %v", cmd.Args); return nil }, io.Discard)
	return &launch{sandbox: &sandbox{machine: m, route: networkRoute{network: "net"}, Config: configuration.Config{Scalars: map[string]string{}}}}
}

func TestPartialNetworkCreation(t *testing.T) {
	e := &engine{present: map[string]bool{}, fail: "net"}
	l := fixtureLaunch(t, e)
	if err := l.networkSetup(); err == nil || !e.present["net"] {
		t.Fatal("expected partial creation")
	}
	e.fail = ""
	ctx, cancel := context.WithCancel(l.ctx)
	l.ctx = ctx
	cancel()
	l.rollback()
	if len(e.present) != 0 || !slices.Equal(e.mutations, []string{"network create --label jailbox.config-digest= net", "network rm net"}) {
		t.Fatal(e.mutations)
	}
	l = fixtureLaunch(t, e)
	l.snapshot.Networks = map[string]podman.Observation{"net": {Data: []byte("{}")}}
	if err := l.networkSetup(); err != nil || len(l.changes.attempted) != 0 || len(e.mutations) != 2 {
		t.Fatal("preexisting network claimed", err)
	}
}

func TestRollbackSurvivors(t *testing.T) {
	for _, tc := range []struct {
		fail string
		want []string
	}{
		{"dev", []string{"rm -f dev"}},
		{"proxy", []string{"rm -f dev", "rm -f proxy", "volume rm home"}},
		{"", []string{"rm -f dev", "rm -f proxy", "volume rm home", "network rm net"}},
	} {
		t.Run("failure-"+tc.fail, func(t *testing.T) {
			e := &engine{present: map[string]bool{"dev": true, "proxy": true, "home": true, "net": true}, fail: tc.fail}
			l := fixtureLaunch(t, e)
			l.changes.attempted = []inventory.Target{inventory.Network("net"), inventory.Container("proxy"), inventory.Volume("home"), inventory.Container("dev")}
			l.paths.generation = l.project + "/credentials"
			if err := os.Mkdir(l.paths.generation, 0700); err != nil {
				t.Fatal(err)
			}
			l.changes.paths = []string{l.paths.generation}
			if err := os.Mkdir(l.paths.dir, 0700); err != nil {
				t.Fatal(err)
			}
			record := l.paths.dir + "/project-identity"
			if err := os.WriteFile(record, []byte("initial"), 0600); err != nil {
				t.Fatal(err)
			}
			l.changes.identity = true
			l.rollback()
			if missing(record) != (tc.fail == "") {
				t.Fatal("identity must survive exactly when resources do")
			}
			if !slices.Equal(e.mutations, tc.want) || missing(l.paths.generation) != (tc.fail != "dev") {
				t.Fatal(e.mutations)
			}
		})
	}
}

func TestHomeAdvice(t *testing.T) {
	for _, tc := range []struct{ labels, request, want string }{
		{`{}`, "true", "EPHEMERAL_HOME=false"},
		{`{"jailbox.ephemeral-home":"true"}`, "false", "Keep EPHEMERAL_HOME=true"},
		{`{"jailbox.ephemeral-home":"bad"}`, "false", "corrupt"},
		{`{"jailbox.home-generation":"incomplete"}`, "true", "pending"},
	} {
		l := fixtureLaunch(t, nil)
		l.Scalars["EPHEMERAL_HOME"] = tc.request
		l.snapshot.Volumes = map[string]podman.Observation{"home": {Data: []byte(`{"Labels":` + tc.labels + `}`)}}
		l.snapshot.Containers = map[string]podman.Observation{"dev": {Data: []byte("{}")}}
		err := l.checkHome(true)
		if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "--config") || !strings.Contains(err.Error(), "jailcore up") {
			t.Errorf("%s: %v", tc.labels, err)
		}
	}
}

func TestValidationAdvice(t *testing.T) {
	l := fixtureLaunch(t, nil)
	for _, tc := range []struct {
		problem error
		want    string
		refuse  bool
	}{
		{resources.ErrProof, "Retry first", true},
		{compatibility.Refusal("unsafe"), "unsafe", true},
		{resources.LocalProblem("permissions"), "permissions", false},
	} {
		l.converging = false
		err := l.validation(tc.problem)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "refusing sandbox reuse") != tc.refuse {
			t.Fatal(tc.problem, err)
		}
		l.converging = true
		if err := l.validation(tc.problem); err == nil || !strings.Contains(err.Error(), "sandbox convergence failed") {
			t.Fatal(tc.problem, err)
		}
	}
	if l.validation(io.ErrUnexpectedEOF) != io.ErrUnexpectedEOF {
		t.Fatal("lost failed inspection")
	}
}

func TestReadinessStopsAtFailedSSH(t *testing.T) {
	l := fixtureLaunch(t, nil)
	l.program = l.project + "/jailcore"
	l.state.dev = "running"
	l.state.proxy = "running"
	l.Arrays = map[string][]string{"EGRESS_ALLOW": {"example.com"}}
	calls := 0
	l.ops = resources.New(nil, func(cmd *exec.Cmd) error {
		calls++
		if cmd.Args[0] != "ssh" || !strings.HasSuffix(cmd.Args[len(cmd.Args)-1], " readiness full") {
			t.Fatal(cmd.Args)
		}
		return errors.New("lost connection")
	}, io.Discard)
	err := l.health()
	if calls != 1 || err == nil || !strings.Contains(err.Error(), "SSH validation command failed") {
		t.Fatal(calls, err)
	}
}

func TestForwardingRecoveryScope(t *testing.T) {
	l := fixtureLaunch(t, nil)
	l.paths.forward = l.paths.dir + "/forwarding"
	l.state.dev = "absent"
	if err := l.checkForwarding(); err != nil {
		t.Fatal(err)
	}
	l.state.dev = "running"
	l.git = "git"
	if err := l.checkForwarding(); err == nil || l.recovery {
		t.Fatal("accepted missing forwarding")
	}
	if err := os.MkdirAll(l.paths.forward, 0700); err != nil {
		t.Fatal(err)
	}
	l.state.dev = "absent"
	if err := l.checkForwarding(); err == nil || !strings.Contains(err.Error(), "orphaned") {
		t.Fatal(err)
	}
	l.git = "git"
	l.state.dev = "exited"
	l.program = l.project + "/jailcore"
	if err := l.checkForwarding(); err == nil || l.recovery {
		t.Fatal("accepted failed recovery-plan inspection")
	}
	if missing(l.paths.forward) {
		t.Fatal("removed forwarding during inspection")
	}
}

func TestRollbackUnknownSurvivor(t *testing.T) {
	e := &engine{present: map[string]bool{"net": true, "home": true}}
	l := fixtureLaunch(t, e)
	e.absent = errors.New("failed survivor inspection")
	l.changes.attempted = []inventory.Target{inventory.Network("net"), inventory.Volume("home"), inventory.Container("dev")}
	l.paths.generation = l.project + "/credentials"
	if err := os.Mkdir(l.paths.generation, 0700); err != nil {
		t.Fatal(err)
	}
	l.changes.paths = []string{l.paths.generation}
	l.rollback()
	if missing(l.paths.generation) || len(e.mutations) != 0 {
		t.Fatal("lost dependencies on failed inspection", e.mutations)
	}
}

func TestEgressFailureOrder(t *testing.T) {
	for _, failure := range []string{"external", "policy", "run", "start"} {
		t.Run(failure, func(t *testing.T) {
			e := &engine{present: map[string]bool{"net": true}}
			l := fixtureLaunch(t, e)
			l.Arrays = map[string][]string{"EGRESS_ALLOW": {"example.org"}}
			l.snapshot.Networks = map[string]podman.Observation{"net": {Data: []byte("{}")}}
			l.state.proxy = "absent"
			want := []string{"network create --label jailbox.config-digest= net-external"}
			switch failure {
			case "external":
				e.fail = "net-external"
			case "policy":
				if err := os.Mkdir(l.paths.dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(l.paths.dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(l.paths.dir+"/tinyproxy.conf", nil, 0400); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(l.paths.dir+"/tinyproxy.conf", 0400); err != nil {
					t.Fatal(err)
				}
			case "run":
				e.fail = "proxy"
			case "start":
				l.state.proxy = "exited"
				e.present["proxy"] = true
				e.fail = "proxy"
				want = append(want, "start proxy")
			}
			err := l.networkSetup()
			if err == nil {
				t.Fatal("continued after failure", e.mutations)
			}
			if failure == "policy" && (missing(l.paths.dir+"/tinyproxy-filter") || !errors.Is(err, os.ErrPermission)) {
				t.Fatal("did not reach policy write", err)
			}
			if failure == "run" {
				if len(e.mutations) != 2 || !strings.HasPrefix(e.mutations[1], "run -d --name proxy ") {
					t.Fatal(e.mutations, err)
				}
				want = append(want, e.mutations[1], "rm -f proxy")
			}
			e.fail = ""
			l.rollback()
			if failure != "start" {
				want = append(want, "network rm net-external")
			}
			if !slices.Equal(e.mutations, want) || !e.present["net"] || e.present["proxy"] != (failure == "start") {
				t.Fatal(e.mutations, want)
			}
		})
	}
}

func TestFailedDrain(t *testing.T) {
	e := &engine{present: map[string]bool{}}
	l := fixtureLaunch(t, e)
	l.program = l.project + "/jailcore"
	l.paths.relay = l.paths.dir + "/git-relay"
	l.recovery = true
	clone := l.paths.relay + "/clone"
	if err := os.MkdirAll(clone, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(l.paths.relay, 0755); err != nil {
		t.Fatal(err)
	}
	err := l.converge()
	if err == nil || !strings.Contains(err.Error(), "private directory") || l.changes.forwarding || len(e.mutations) != 0 {
		t.Fatal("published after failed drain", err, e.mutations)
	}
	l.changes.forwarding = true
	l.changes.paths = []string{clone}
	l.rollback()
	if missing(clone) {
		t.Fatal("removed clone despite failed drain")
	}
}

func TestRelayProofInSession(t *testing.T) {
	l := fixtureLaunch(t, nil)
	l.program = l.project + "/jailcore"
	l.state.dev = "running"
	l.git = "git"
	l.proof = &batch.Proof{Challenge: strings.Repeat("a", 64), Expected: strings.Repeat("b", 64)}
	calls := 0
	l.ops = resources.New(nil, func(cmd *exec.Cmd) error {
		calls++
		var checks []readiness.Check
		if err := json.NewDecoder(cmd.Stdin).Decode(&checks); err != nil {
			t.Fatal(err)
		}
		if len(checks) != 2 || checks[0].Kind != "proof" || len(checks[0].Args) != 1 || string(checks[0].Args[0]) != l.proof.Challenge || checks[1].Kind != "session" {
			t.Fatal(checks)
		}
		return readiness.WriteRecord(cmd.Stdout, readiness.Result{Kind: "proof", Output: []byte("wrong\n")})
	}, io.Discard)
	if err := l.health(); calls != 1 || err == nil || !strings.Contains(err.Error(), "Retry first") {
		t.Fatal(calls, err)
	}
}

func TestConnectionRecords(t *testing.T) {
	s := sandbox{machine: &machine{
		paths: runtimePaths{ssh: "/state/ssh config"},
		names: compatibility.Names{Dev: "test-host"}, id: "012345abcdef",
	}, git: "git"}
	s.Scalars = map[string]string{"GIT_RELAY": "hold", "EPHEMERAL_HOME": "false"}
	fields := configapi.Public.Outputs["connection-info"].Fields
	want := "ssh_config\t/state/ssh config\x00ssh_host\ttest-host\x00remote_path\t/home/jailbox/project\x00" +
		"project_id\t012345abcdef\x00proxy_url\t\x00git_relay\thold\x00ephemeral_home\tfalse\x00"
	if got, err := s.connectionRecords(fields); err != nil || got != want {
		t.Fatalf("connection records %q, error %v", got, err)
	}
	for message, declared := range map[string][]configapi.Field{
		"missing connection-info mapping for future": append(slices.Clone(fields), configapi.Field{Name: "future", Type: "string"}),
		"undeclared connection-info mapping":         fields[:len(fields)-1],
	} {
		if got, err := s.connectionRecords(declared); got != "" || err == nil || err.Error() != message {
			t.Errorf("expected empty output and %q, got %q and %v", message, got, err)
		}
	}
}

func TestBuildSelectionChanged(t *testing.T) {
	l := fixtureLaunch(t, &engine{})
	var err error
	l.Config, err = configuration.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"Dockerfile", "Containerfile"} {
		if err := os.WriteFile(l.project+"/"+file, []byte("FROM scratch"), 0600); err != nil {
			t.Fatal(err)
		}
		if file == "Dockerfile" {
			l.build, err = l.Build(l.project, "launch")
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := l.images(); err == nil || !strings.Contains(err.Error(), "Containerfile selection changed") {
		t.Fatal(err)
	}
}

func TestLaunchPortSelection(t *testing.T) {
	e := &engine{}
	l := fixtureLaunch(t, e)
	l.paths.dir = l.project + "/0123456789ab"
	if _, err := l.realSelectPort(); !e.ports || err == nil || !strings.Contains(err.Error(), "no free local SSH port") {
		t.Fatal(e.ports, err)
	}
}

func commitProject(t *testing.T, l *launch) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{{"init", "-b", "main", "--template=", l.project}, {"-C", l.project, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "test"}} {
		if out, err := exec.Command(l.git, args...).CombinedOutput(); err != nil {
			t.Fatal(err, string(out))
		}
	}
}

// The final policy check must inspect the host again after image preparation.
func TestLaunchRechecksProtectedPath(t *testing.T) {
	e := &engine{present: map[string]bool{}}
	l := fixtureLaunch(t, e)
	l.project = t.TempDir()
	l.paths.generation = l.paths.dir + "/ssh-generation"
	l.paths.ssh = l.paths.generation + "/ssh_config"
	l.id = "0123456789ab"
	l.program = "/bin/true"
	l.paths.relay = l.paths.dir + "/git-relay"
	l.port = "50222"
	l.state.dev = "absent"
	l.digest = strings.Repeat("a", 64)
	l.snapshot.Networks = map[string]podman.Observation{"net": {Data: []byte("{}")}}
	l.ops = resources.New(e, (*exec.Cmd).Run, io.Discard)
	l.git = gitrelay.HostGit()
	l.Scalars["GIT_RELAY"] = "hold"
	commitProject(t, l)
	l.Arrays = map[string][]string{"READONLY_PATHS": {"protected"}}
	path := l.project + "/protected"
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.resolve("mounted"); err != nil || !slices.Equal(l.policy.Publication.ReadOnly, []string{"protected"}) {
		t.Fatal(l.policy, err)
	}
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("protected.saved", path); err != nil {
		t.Fatal(err)
	}
	err := l.converge()
	if err == nil || !strings.Contains(err.Error(), "READONLY_PATHS path contains a symlink") || len(e.mutations) != 0 || !missing(l.paths.generation+"/path-policy") {
		t.Fatalf("launch after substitution: %v, mutations %v", err, e.mutations)
	}
}

func TestRollbackRegistrationNotice(t *testing.T) {
	l := fixtureLaunch(t, &engine{present: map[string]bool{"dev": true}})
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := gitrelay.HostGit()
	initRepo := exec.Command(git, "init", "-q", "--template=", l.project)
	initRepo.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	if err := initRepo.Run(); err != nil {
		t.Fatal(err)
	}
	remote := gitrelay.ReviewRemote{Name: "jailbox", Address: "jailbox::0123456789ab"}
	for _, created := range []bool{true, false} {
		reg, err := gitrelay.RegisterReviewRemote(l.ctx, git, l.project, remote)
		if err != nil || !reg.Available || reg.Created != created {
			t.Fatal(reg, err)
		}
		l.changes.registration = reg
		log, err := os.CreateTemp(t.TempDir(), "stderr")
		if err != nil {
			t.Fatal(err)
		}
		old := os.Stderr
		os.Stderr = log
		l.rollback()
		os.Stderr = old
		if err := log.Close(); err != nil {
			t.Fatal(err)
		}
		out, err := os.ReadFile(log.Name())
		if err != nil || strings.Contains(string(out), `Retained host review registration "jailbox"`) != created {
			t.Fatalf("created=%t: %s %v", created, out, err)
		}
	}
}

func TestForwardingWait(t *testing.T) {
	for _, scenario := range []string{"late", "timeout", "cancel", "invalid challenge", "wrong proof", "extra output", "failed SSH"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := fixtureLaunch(t, nil)
				l.program = l.project + "/check"
				// The first check fails. Each subsequent check issues a new challenge.
				script := `#!/bin/sh
set -eu
file="$0.count"
n=0
if test -f "$file"; then read n < "$file"; fi
n=$((n+1))
echo "$n" > "$file"
test "$n" -gt 1
printf '%064d %064d\n' "$n" 1
`
				if scenario == "invalid challenge" {
					script = "#!/bin/sh\necho invalid\n"
				}
				if err := os.WriteFile(l.program, []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
				calls := 0
				failedSSH := exec.Command("false").Run()
				l.ops = resources.New(nil, func(cmd *exec.Cmd) error {
					calls++
					var checks []readiness.Check
					if err := json.NewDecoder(cmd.Stdin).Decode(&checks); err != nil {
						t.Fatal(err)
					}
					if cmd.Stderr != nil || len(checks) != 1 || checks[0].Kind != "proof" || len(checks[0].Args) != 1 || string(checks[0].Args[0]) != fmt.Sprintf("%064d", calls+1) {
						t.Fatal(cmd.Args, checks)
					}
					r := readiness.Result{Kind: "proof", Output: []byte(fmt.Sprintf("%064d\n", 1))}
					if scenario == "timeout" || scenario == "late" && calls == 1 {
						r.Exit = 1
						r.Output = nil
					}
					if scenario == "wrong proof" {
						r.Output = []byte("wrong\n")
					}
					if err := readiness.WriteRecord(cmd.Stdout, r); err != nil {
						t.Fatal(err)
					}
					if scenario == "extra output" {
						io.WriteString(cmd.Stdout, strings.Repeat("x", 100000))
					}
					if scenario == "failed SSH" {
						return failedSSH
					}
					return nil
				}, io.Discard)

				if scenario == "cancel" {
					var cancel context.CancelFunc
					l.ctx, cancel = context.WithTimeout(l.ctx, time.Millisecond)
					defer cancel()
				}
				start := time.Now()
				err := l.waitForTunnel("generation")
				switch scenario {
				case "late":
					if err != nil || calls != 2 {
						t.Fatal(err, calls)
					}
				case "timeout", "failed SSH", "wrong proof", "extra output":
					if err == nil || !strings.Contains(err.Error(), "did not become ready") || calls != 24 || time.Since(start) != 5*time.Second {
						t.Fatal(err, calls, time.Since(start))
					}
				case "cancel":
					if !errors.Is(err, context.DeadlineExceeded) || calls != 0 {
						t.Fatal(err, calls)
					}
				case "invalid challenge":
					if err == nil || !strings.Contains(err.Error(), "invalid forwarding challenge") || calls != 0 {
						t.Fatal(err, calls)
					}

				}
			})
		})
	}
}

func TestSetupRecordRefusesSymlink(t *testing.T) {
	l := fixtureLaunch(t, nil)
	l.paths.dir = l.project
	l.home.id = strings.Repeat("a", 64)
	t.Setenv("PATH", l.project)
	if err := os.WriteFile(l.project+"/ssh", []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	record := l.project + "/home-setup-complete"
	if err := os.Symlink("missing", record); err != nil {
		t.Fatal(err)
	}
	if err := l.setup(); err == nil || !strings.Contains(err.Error(), "unsafe home setup completion path") {
		t.Fatal(err)
	}
	if target, err := os.Readlink(record); err != nil || target != "missing" {
		t.Fatal(target, err)
	}
}

func TestForwardingDiagnostics(t *testing.T) {
	l := fixtureLaunch(t, nil)
	l.paths.generation = l.project
	l.program = l.project + "/check"
	if err := os.WriteFile(l.project+"/container-id", []byte(strings.Repeat("a", 64)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l.program, []byte("#!/bin/sh\necho service >&2\nprintf '%064d %064d\\n' 1 2\n"), 0700); err != nil {
		t.Fatal(err)
	}
	log, err := os.CreateTemp(l.project, "diagnostics")
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	old := os.Stderr
	os.Stderr = log
	defer func() { os.Stderr = old }()
	l.ops = resources.New(nil, func(cmd *exec.Cmd) error {
		if cmd.Stderr != nil {
			io.WriteString(cmd.Stderr, "ssh\n")
		}
		return readiness.WriteRecord(cmd.Stdout, readiness.Result{Kind: "proof", Output: []byte(fmt.Sprintf("%064d\n", 2))})
	}, io.Discard)
	if err := l.waitForTunnel("generation"); err != nil {
		t.Fatal(err)
	}
	if err := l.forwardHealth(false); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(log.Name()); err != nil || string(data) != "service\nssh\n" {
		t.Fatal(string(data), err)
	}
}

func TestRollbackFilledRelay(t *testing.T) {
	l := fixtureLaunch(t, &engine{present: map[string]bool{}})
	l.git = gitrelay.HostGit()
	l.paths.relay = filepath.Join(l.paths.dir, "git-relay")
	l.project = filepath.Join(l.project, "project")
	if err := os.MkdirAll(l.paths.relay, 0700); err != nil {
		t.Fatal(err)
	}
	commitProject(t, l)
	clone := filepath.Join(l.paths.relay, "clone")
	incoming := filepath.Join(l.paths.relay, "incoming")
	l.changes.paths = []string{clone}
	if err := l.changes.filled.Prepare(l.ctx, l.paths.relay, l.git, l.project, io.Discard); err != nil {
		t.Fatal(err)
	}
	if missing(incoming) {
		t.Fatal("missing fill")
	}
	l.rollback()
	if !missing(incoming) || !missing(clone) || missing(l.paths.relay) {
		t.Fatal("incorrect rollback")
	}
}

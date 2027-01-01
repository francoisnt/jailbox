package commands

import (
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/inventory"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/pathpolicy"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/sshport"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// launchPermissions binds the frontend check to the host inputs core verifies.
type launchPermissions struct {
	expected, verified hostinputs.LaunchDigest
	scope              string
}

// homeSetup tracks the SSH command, staged provider and completion record for a new home.
type homeSetup struct {
	frame, provider, id string
	active, retain      bool
}

// rollbackInventory records attempted changes even when creation reports an error.
type rollbackInventory struct {
	attempted                  []inventory.Target
	paths                      []string
	tags                       map[string]string
	registration               gitrelay.Registration
	filled                     gitrelay.FilledCopies
	forwarding, collision      bool
	identity, stateDir, portal bool
}

type launch struct {
	*sandbox
	permissions launchPermissions
	home        homeSetup
	changes     rollbackInventory
	manifest    string
	commit      string
	uid         string
}

func up(m *machine, _ []string) error {
	check := hostinputs.LaunchDigest(os.Getenv(hostinputs.LaunchCheckEnv))
	os.Unsetenv(hostinputs.LaunchCheckEnv)
	s, err := m.load("launch")
	if err != nil {
		return err
	}
	l := &launch{sandbox: s, permissions: launchPermissions{expected: check}}
	if err = l.prepare(); err != nil {
		return err
	}
	if err = l.recheckProject(); err != nil {
		return err
	}
	if l.identityCheck.Missing {
		l.changes.stateDir = missing(l.paths.dir)
		if err = resources.CreateState(l.ctx, l.paths.dir); err != nil {
			return err
		}
		if err = l.identityCheck.Store(l.ctx, l.paths.dir, l.project, false); err != nil {
			return err
		}
		l.identityCheck.Missing = false
		l.changes.identity = true
	}
	l.converging = true
	err = l.converge()
	if err == nil {
		err = l.recheckProject()
		if err == nil && l.identityCheck.Pending && l.state.dev != "absent" {
			l.changes.registration, err = gitrelay.RestoreReview(l.ctx, l.paths.relay, l.git, l.project, l.id, os.Stderr)
		}
		if err == nil && l.identityCheck.Pending {
			err = l.identityCheck.Store(l.ctx, l.paths.dir, l.project, false)
		}
	}
	if err != nil {
		// The original failure owns the exit status, including during a second
		// terminal interrupt. Children started during cleanup inherit the ignores.
		signal.Ignore(syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
		fmt.Fprintln(os.Stderr, "Error:", err)
		l.rollback()
		var f failure
		if errors.As(err, &f) {
			return gitrelay.ExitStatus(f.code)
		}
		return gitrelay.ExitStatus(1)
	}
	l.changes.registration.FinishRegistration(l.ctx, l.paths.relay, l.git, os.Stderr)
	// Port publication is advisory once the sandbox is ready.
	if err = fault.Do("store-ssh-port", func() error {
		return sshport.Store(l.ctx, l.paths.dir, l.port, os.Stderr)
	}); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not store local SSH port %s; the sandbox is ready.\n", l.port)
	}
	fmt.Println("✅ Sandbox is ready")
	return nil
}

func (l *launch) inputDigest(staged hostinputs.SetupScripts) (hostinputs.LaunchDigest, error) {
	pair, err := hostinputs.SetupPair(l.project, hostinputs.SetupScripts{
		Provider: l.Scalars["SETUP_INPUT_SCRIPT"], Recipient: l.Scalars["HOME_SETUP_SCRIPT"],
	}, staged)
	if err != nil {
		return "", err
	}
	if err := hostinputs.RequireCheckout(l.project); err != nil {
		return "", err
	}
	return hostinputs.LaunchInputs{
		Project: l.project, Directory: l.identityCheck.Token(), SetupDigest: pair, RelayScope: l.permissions.scope,
		RelayMode: l.Scalars["GIT_RELAY"], ProjectConfig: l.Scalars["GIT_RELAY_PROJECT_CONFIG"],
		Allow: strings.Join(l.Arrays["GIT_RELAY_ALLOW"], ","),
	}.Digest(), nil
}

func (l *launch) checkInputs() error {
	// Launch uses the project path, while this process stays in the original directory.
	if l.permissions.expected != "" {
		cwd, err := os.Stat(".")
		target, targetErr := os.Stat(l.project)
		if err != nil || targetErr != nil || !os.SameFile(cwd, target) {
			return errors.New("project changed before launch. Review it and launch again")
		}
	}
	inputs, err := l.inputDigest(hostinputs.SetupScripts{})
	if err != nil {
		return err
	}
	if l.permissions.expected != "" && l.permissions.expected != inputs {
		return errors.New("host permission inputs changed before launch. Review them and launch again")
	}
	l.permissions.verified = inputs
	return nil
}

func (l *launch) prepare() error {
	if err := l.observe(false); err != nil {
		return err
	}
	if err := l.detect(); err != nil {
		return err
	}
	if err := l.inspect("launch"); err != nil {
		return err
	}
	var err error
	if l.state.dev != "absent" && l.state.dev != "running" {
		free, e := l.available()
		if e != nil {
			return e
		}
		if !free {
			return l.refuse("local SSH port " + l.port + " is in use. Free the port and launch again to resume this container")
		}
	}
	if err = l.checkForwarding(); err != nil {
		return err
	}
	projectConfig := l.Scalars["GIT_RELAY_PROJECT_CONFIG"] == "true"
	if l.mode() == "direct" || projectConfig {
		existing := ""
		if l.state.dev != "absent" {
			existing = l.paths.relay
		}
		l.permissions.scope, err = gitrelay.Scope(l.ctx, l.git, l.project, projectConfig, gitrelay.Mode(l.mode()), existing)
		if err != nil {
			return err
		}
	}
	if l.permissions.expected != "" {
		if err = l.checkInputs(); err != nil {
			return err
		}
	}
	if l.state.dev == "absent" || l.recovery {
		if !l.recovery {
			if err = gitrelay.ValidateRemotes(l.ctx, l.git, l.project); err != nil {
				return err
			}
		}
		l.manifest, err = l.describe()
		if err != nil {
			return err
		}
		if l.recovery {
			if err = l.storage(); err != nil {
				return err
			}
		}
	}
	if l.state.dev == "absent" {
		if l.state.retention == "" && l.Scalars["HOME_SETUP_SCRIPT"] != "" {
			l.home.frame, err = argv.Encode("jailcore up home setup", []string{"/run/jailbox-sshd/home-setup"})
			if err != nil {
				return err
			}
			if l.Scalars["SETUP_INPUT_SCRIPT"] != "" && l.permissions.verified == "" {
				if err = l.checkInputs(); err != nil {
					return err
				}
			}
		}
		if err = l.images(); err != nil {
			return err
		}
	}
	if l.egress() && l.state.proxy == "absent" {
		if err = l.ops.ProxyImage(l.ctx, resources.ProxyBuild{Release: version, Tag: l.names.Proxy}); err != nil {
			return err
		}
	}
	if err = l.health(); err != nil {
		return err
	}
	if l.state.dev == "absent" {
		l.port, err = l.selectPort()
		if err != nil {
			return err
		}
	}
	return l.ctx.Err()
}

func (l *launch) images() error {
	image, stage, wrapper := l.Scalars["DEV_IMAGE"], l.Scalars["DEV_TARGET_STAGE"], l.names.Dev+"-image"
	external := image != ""
	names := []string{wrapper}
	if !external {
		names = append(names, l.names.Dev+"-dev")
	}
	if l.egress() && l.state.proxy == "absent" {
		names = append(names, l.names.Proxy)
	}
	l.changes.tags = make(map[string]string)
	for _, name := range names {
		tag := "localhost/" + name + ":latest"
		id, err := l.ops.ImageTag(l.ctx, tag)
		if err != nil {
			return fmt.Errorf("could not inspect project image tag '%s' before launch", tag)
		}
		l.changes.tags[tag] = id
	}
	if external {
		fmt.Println("📦 Using dev image:", image)
	} else {
		image = l.names.Dev + "-dev"
		build, err := l.Build(l.project, "build")
		if err != nil {
			return err
		}
		if build.Path != l.build.Path {
			return errors.New("Containerfile selection changed during launch. Check the project build files and launch again.")
		}
		l.build = build
		if err = l.ops.BuildImage(l.ctx, resources.Build{Project: l.project, Tag: image, Path: build.Path, Stage: stage, Context: build.Context}); err != nil {
			return err
		}
	}
	fmt.Println("🔍 Validating dev image...")
	manager, err := l.ops.ValidateImage(l.ctx, image, stage)
	if err != nil {
		return err
	}
	fmt.Println("  Package manager:", manager)
	if err = l.resolve("mounted"); err != nil {
		return err
	}
	if err = l.ops.Prepare(l.ctx, version, resources.Wrapper{
		Image: image, Tag: wrapper, UID: strconv.Itoa(os.Geteuid()),
		External: external, Stage: stage, Manager: manager,
	}); err != nil {
		return err
	}
	l.uid, err = l.ops.ManagedID(l.ctx, wrapper)
	return err
}

func (l *launch) networkSetup() error {
	if l.snapshot.Networks[l.route.network].Data == nil {
		l.changes.attempted = append(l.changes.attempted, inventory.Network(l.route.network))
		n := resources.Network{Name: l.route.network, Label: l.label()}
		if !l.egress() {
			return l.ops.CreatePlainNetwork(l.ctx, n)
		}
		if err := l.ops.InternalNetwork(l.ctx, n, l.id); err != nil {
			return err
		}
	}
	if !l.egress() {
		return nil
	}
	external := l.names.Network + "-external"
	if l.snapshot.Networks[external].Data == nil {
		l.changes.attempted = append(l.changes.attempted, inventory.Network(external))
		if err := l.ops.CreateExternalNetwork(l.ctx, resources.Network{Name: external, Label: l.label()}); err != nil {
			return err
		}
	}
	subnet, err := l.ops.Subnet(l.ctx, l.route.network)
	if err != nil {
		return fmt.Errorf("could not determine subnet of internal network %s: %w", l.route.network, err)
	}
	if err = l.setProxy(subnet); err != nil {
		return err
	}
	switch l.state.proxy {
	case "running":
		return nil
	case "absent":
		if err = resources.CreateState(l.ctx, l.paths.dir); err != nil {
			return err
		}
		files := l.proxyFiles(subnet)
		for _, path := range []string{files.Filter, files.Conf} {
			if missing(path) {
				l.changes.paths = append(l.changes.paths, path)
			}
		}
		if err = files.Write(l.ctx); err != nil {
			return err
		}
		l.changes.attempted = append(l.changes.attempted, inventory.Container(l.names.Proxy))
		return l.ops.RunProxy(l.ctx, resources.Proxy{
			Name: l.names.Proxy, Label: l.label(), External: external, Internal: l.route.network, IP: l.route.proxyIP,
			Files: files, Image: l.names.Proxy,
		})
	default:
		return l.ops.StartProxy(l.ctx, l.names.Proxy)
	}
}

func (l *launch) create() error {
	if err := resources.CreateState(l.ctx, l.paths.dir); err != nil {
		return err
	}
	l.changes.paths = append(l.changes.paths, l.paths.generation)
	if err := l.ops.CreateSSH(l.ctx, l.credentials()); err != nil {
		return err
	}
	if err := l.prepareRelay(); err != nil {
		return err
	}
	mode := "bind"
	if l.home.frame != "" {
		mode = "initialize"
	}
	if err := l.resolve(mode); err != nil {
		return err
	}
	if err := fault.Do("path-policy-file", func() error {
		return pathpolicy.PublishFile(l.policy, os.Stderr, pathpolicy.Launch{
			Directory: l.paths.generation + "/path-policy", Mode: l.mode(), Digest: l.digest, Commit: l.commit,
			Project: l.project, Source: l.source(),
		})
	}); err != nil {
		return err
	}
	if l.state.retention == "" {
		generation := "plain"
		if l.home.frame != "" {
			if err := l.stageSetup(); err != nil {
				return err
			}
			generation = l.home.id
		}
		l.changes.attempted = append(l.changes.attempted, inventory.Volume(l.names.Home))
		if err := l.inventory().CreateHome(inventory.Home{Name: l.names.Home, Ephemeral: l.Scalars["EPHEMERAL_HOME"], Generation: generation}); err != nil {
			return preserve(err)
		}
	}
	if err := l.storage(); err != nil {
		return err
	}
	return l.publish()
}

func (l *launch) start() error {
	switch l.state.dev {
	case "running":
		return nil
	case "absent":
		created, err := resources.CreatePortal(l.paths.portal)
		if err != nil {
			return err
		}
		l.changes.portal = created
		token, err := resources.PortalToken(l.paths.portal)
		if err != nil {
			return err
		}
		c := resources.Config{
			Portal: l.paths.portal, PortalToken: token,
			Name: l.names.Dev, Generation: l.paths.generation, Label: l.label(), UID: l.uid,
			Network: l.route.network, Proxy: l.route.proxyURL, Volume: l.names.Home, User: "jailbox", Port: l.port,
			Source: l.source(), Remote: remote,
			Limits: resources.Limits{
				Memory: l.Scalars["MEMORY_LIMIT"], CPU: l.Scalars["CPU_LIMIT"], PIDs: l.Scalars["PIDS_LIMIT"],
			},
		}
		fmt.Println("🚢 Starting jailbox...")
		l.changes.attempted = append(l.changes.attempted, inventory.Container(l.names.Dev))
		return preserve(l.ops.Launch(l.ctx, c, l.names.Dev+"-image"))
	default:
		if err := l.ops.StartDevelopment(l.ctx, l.names.Dev); err != nil {
			return l.refuse("could not start development container '" + l.names.Dev + "'")
		}
		return nil
	}
}

func (l *launch) converge() error {
	if l.recovery {
		if err := l.retire(); err != nil {
			return err
		}
		if err := l.publish(); err != nil {
			return err
		}
	}
	if err := l.networkSetup(); err != nil {
		return err
	}
	if l.state.dev == "absent" {
		if err := l.create(); err != nil {
			return err
		}
	}
	if l.permissions.expected != "" {
		if err := l.checkInputs(); err != nil {
			return err
		}
	}
	if err := l.recheckProject(); err != nil {
		return err
	}
	if err := l.start(); err != nil {
		return err
	}
	l.snapshot = compatibility.Observe(l.ctx, l.engine, l.names, compatibility.PostStart)
	port, err := l.snapshot.Port(l.names.Dev)
	if err != nil {
		return l.problem(err)
	}
	if strconv.Itoa(port) != l.port {
		return l.refuse(fmt.Sprintf("development container publishes SSH port %d; expected %s", port, l.port))
	}
	if err = l.ops.WaitSSH(l.ctx, l.target()); err != nil {
		return err
	}
	if err = l.structure(); err != nil {
		return err
	}
	mode := "launch"
	if l.state.dev == "running" {
		mode = "reuse"
	}
	if err = l.session(resources.Session{Mode: mode}); err != nil {
		return err
	}
	if l.egress() {
		if err = l.proxyReady(); err != nil {
			return err
		}
		if err = l.checkEgress(true); err != nil {
			return err
		}
	}
	if mode == "reuse" {
		l.reconcile()
	}
	if l.changes.forwarding {
		if err = l.startForwarding(); err != nil {
			return err
		}
	}
	if l.home.id != "" {
		if err = l.setup(); err != nil {
			return err
		}
		l.reconcile()
		if l.changes.forwarding && l.forwardHealth(false) != nil {
			return l.refuse("host forwarding is unavailable after home setup")
		}
	}
	return l.ops.GitSession(l.ctx, l.target())
}

func (l *launch) realSelectPort() (string, error) {
	port, err := sshport.Select(l.ctx, l.engine, l.paths.dir, os.Stderr)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(port), nil
}

func (l *launch) realAvailable() (bool, error) { return sshport.Available(l.port) }

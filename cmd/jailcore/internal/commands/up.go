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
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/sshport"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

type launch struct {
	*sandbox
	registration                                                          gitrelay.Registration
	attempted                                                             []inventory.Target
	paths                                                                 []string
	tags                                                                  map[string]string
	forwarding, collision, setupActive, retainHome                        bool
	check, scope, inputs, manifest, commit, uid, frame, provider, setupID string
}

func up(m *machine, _ []string) error {
	check := os.Getenv("_JAILBOX_LAUNCH_CHECK")
	os.Unsetenv("_JAILBOX_LAUNCH_CHECK")
	s, err := m.load("launch")
	if err != nil {
		return err
	}
	l := &launch{sandbox: s, check: check}
	if err = l.prepare(); err != nil {
		return err
	}
	l.converging = true
	err = l.converge()
	if err == nil {
		err = l.ctx.Err()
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
	l.registration.FinishRegistration(l.ctx, l.relay, l.git, os.Stderr)
	// Port publication is advisory once the sandbox is ready.
	if err = fault.Do("store-ssh-port", func() error {
		return sshport.Store(l.ctx, l.dir, l.port, os.Stderr)
	}); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not store local SSH port %s; the sandbox is ready.\n", l.port)
	}
	fmt.Println("✅ Sandbox is ready")
	return nil
}

func (l *launch) inputDigest(provider, recipient string) (string, error) {
	pair, err := hostinputs.SetupPair(l.project, l.Scalars["SETUP_INPUT_SCRIPT"], l.Scalars["HOME_SETUP_SCRIPT"], provider, recipient)
	if err != nil {
		return "", err
	}
	workspace, err := hostinputs.Workspace(l.project, l.Scalars["GIT_RELAY"])
	if err != nil {
		return "", err
	}
	if (workspace == "clone") != (l.git != "") {
		return "", errors.New("workspace changed before launch. Review it and launch again")
	}
	return hostinputs.Digest(l.project, workspace, pair, l.scope, l.Scalars["GIT_RELAY"], l.Scalars["GIT_RELAY_PROJECT_CONFIG"], strings.Join(l.Arrays["GIT_RELAY_ALLOW"], ",")), nil
}

func (l *launch) checkInputs() error {
	// Podman will bind by path, while this process stays in the original directory.
	if l.check != "" {
		cwd, err := os.Stat(".")
		target, targetErr := os.Stat(l.project)
		if err != nil || targetErr != nil || !os.SameFile(cwd, target) {
			return errors.New("project changed before launch. Review it and launch again")
		}
	}
	inputs, err := l.inputDigest("", "")
	if err != nil {
		return err
	}
	if l.check != "" && l.check != inputs {
		return errors.New("host permission inputs changed before launch. Review them and launch again")
	}
	l.inputs = inputs
	return nil
}

func (l *launch) prepare() error {
	if err := l.detect(true); err != nil {
		return err
	}
	if err := l.observe(false); err != nil {
		return err
	}
	if err := l.inspect("launch"); err != nil {
		return err
	}
	var err error
	if l.devState != "absent" && l.devState != "running" {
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
	if l.git != "" && (l.mode() == "direct" || projectConfig) {
		existing := ""
		if l.devState != "absent" {
			existing = l.relay
		}
		l.scope, err = gitrelay.Scope(l.ctx, l.git, l.project, projectConfig, l.mode(), existing)
		if err != nil {
			return err
		}
	}
	if l.check != "" {
		if err = l.checkInputs(); err != nil {
			return err
		}
	}
	if l.git != "" && (l.devState == "absent" || l.recovery) {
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
	if l.devState == "absent" {
		if l.retention == "" && l.Scalars["HOME_SETUP_SCRIPT"] != "" {
			l.frame, err = argv.Encode("jailcore up home setup", []string{"/run/jailbox-sshd/home-setup"})
			if err != nil {
				return err
			}
			if l.Scalars["SETUP_INPUT_SCRIPT"] != "" && l.inputs == "" {
				if err = l.checkInputs(); err != nil {
					return err
				}
			}
		}
		if err = l.images(); err != nil {
			return err
		}
	}
	if l.egress() && l.proxyState == "absent" {
		if err = l.ops.ProxyImage(l.ctx, resources.ProxyBuild{Release: version, Tag: l.proxy}); err != nil {
			return err
		}
	}
	if err = l.health(false); err != nil {
		return err
	}
	if l.devState == "absent" {
		l.port, err = l.selectPort()
		if err != nil {
			return err
		}
	}
	return l.ctx.Err()
}

func (l *launch) images() error {
	image, stage, wrapper := l.Scalars["DEV_IMAGE"], l.Scalars["DEV_TARGET_STAGE"], l.dev+"-image"
	external := image != ""
	if l.git != "" {
		names := []string{wrapper}
		if !external {
			names = append(names, l.dev+"-dev")
		}
		if l.egress() && l.proxyState == "absent" {
			names = append(names, l.proxy)
		}
		l.tags = make(map[string]string)
		for _, name := range names {
			tag := "localhost/" + name + ":latest"
			id, err := l.ops.ImageTag(l.ctx, tag)
			if err != nil {
				return fmt.Errorf("could not inspect project image tag '%s' before launch", tag)
			}
			l.tags[tag] = id
		}
	}
	if external {
		fmt.Println("📦 Using dev image:", image)
	} else {
		image = l.dev + "-dev"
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

func (l *launch) runtimeDir() error {
	if missing(l.dir) {
		l.paths = append(l.paths, l.dir)
	}
	return resources.CreateState(l.ctx, l.dir)
}

func (l *launch) networkSetup() error {
	if l.snapshot.Networks[l.networkName].Data == nil {
		l.attempted = append(l.attempted, inventory.Network(l.networkName))
		n := resources.Network{Name: l.networkName, Label: l.label()}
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
	external := l.network + "-external"
	if l.snapshot.Networks[external].Data == nil {
		l.attempted = append(l.attempted, inventory.Network(external))
		if err := l.ops.CreateExternalNetwork(l.ctx, resources.Network{Name: external, Label: l.label()}); err != nil {
			return err
		}
	}
	subnet, err := l.ops.Subnet(l.ctx, l.networkName)
	if err != nil {
		return fmt.Errorf("could not determine subnet of internal network %s: %w", l.networkName, err)
	}
	if err = l.setProxy(subnet); err != nil {
		return err
	}
	switch l.proxyState {
	case "running":
		return nil
	case "absent":
		if err = l.runtimeDir(); err != nil {
			return err
		}
		files := l.proxyFiles(subnet)
		for _, path := range []string{files.Filter, files.Conf} {
			if missing(path) {
				l.paths = append(l.paths, path)
			}
		}
		if err = files.Write(l.ctx); err != nil {
			return err
		}
		l.attempted = append(l.attempted, inventory.Container(l.proxy))
		return l.ops.RunProxy(l.ctx, resources.Proxy{
			Name: l.proxy, Label: l.label(), External: external, Internal: l.networkName, IP: l.ip,
			Filter: files.Filter, Conf: files.Conf, Image: l.proxy, Hosts: files.Hosts,
		})
	default:
		return l.ops.StartProxy(l.ctx, l.proxy)
	}
}

func (l *launch) create() error {
	if err := l.runtimeDir(); err != nil {
		return err
	}
	l.paths = append(l.paths, l.generation)
	if err := l.ops.CreateSSH(l.ctx, l.credentials()); err != nil {
		return err
	}
	if err := l.prepareRelay(); err != nil {
		return err
	}
	mode := "bind"
	if l.frame != "" {
		mode = "initialize"
	}
	if err := l.resolve(mode); err != nil {
		return err
	}
	if err := fault.Do("path-policy-file", func() error {
		return pathpolicy.PublishFile(l.policy, os.Stderr, pathpolicy.Launch{
			Directory: l.generation + "/path-policy", Mode: l.mode(), Digest: l.digest, Commit: l.commit,
			Project: l.project, Source: l.source(),
		})
	}); err != nil {
		return err
	}
	if l.retention == "" {
		generation := "plain"
		if l.frame != "" {
			if err := l.stageSetup(); err != nil {
				return err
			}
			generation = l.setupID
		}
		l.attempted = append(l.attempted, inventory.Volume(l.home))
		if err := l.inventory().CreateHome(inventory.Home{Name: l.home, Ephemeral: l.Scalars["EPHEMERAL_HOME"], Generation: generation}); err != nil {
			return preserve(err)
		}
	}
	if l.git != "" {
		if err := l.storage(); err != nil {
			return err
		}
		return l.publish()
	}
	return nil
}

func (l *launch) start() error {
	switch l.devState {
	case "running":
		return nil
	case "absent":
		c := resources.Config{
			Name: l.dev, Generation: l.generation, Label: l.label(), UID: l.uid,
			Network: l.networkName, Proxy: l.url, Volume: l.home, User: "jailbox", Port: l.port,
			Source: l.source(), Remote: remote, Memory: l.Scalars["MEMORY_LIMIT"],
			CPU: l.Scalars["CPU_LIMIT"], PIDs: l.Scalars["PIDS_LIMIT"],
			Writable: l.policy.Writable, Overlays: l.policy.Overlays, Hidden: l.policy.Hidden,
		}
		fmt.Println("🚢 Starting jailbox...")
		l.attempted = append(l.attempted, inventory.Container(l.dev))
		return preserve(l.ops.Launch(l.ctx, c, l.dev+"-image"))
	default:
		if err := l.ops.StartDevelopment(l.ctx, l.dev); err != nil {
			return l.refuse("could not start development container '" + l.dev + "'")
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
	if l.devState == "absent" {
		if err := l.create(); err != nil {
			return err
		}
	}
	if l.check != "" {
		if err := l.checkInputs(); err != nil {
			return err
		}
	}
	if err := l.start(); err != nil {
		return err
	}
	l.snapshot = compatibility.Observe(l.ctx, l.engine, l.names())
	port, err := l.snapshot.Port(l.dev)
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
	if l.devState == "running" {
		mode = "reuse"
	}
	if err = l.session(resources.Session{Mode: mode}); err != nil {
		return err
	}
	if l.egress() {
		if err = l.proxyReady(); err != nil {
			return err
		}
	}
	if err = l.ops.Downloader(l.ctx, version, l.dev, l.url); err != nil {
		return preserve(err)
	}
	if l.egress() {
		if err = l.checkEgress("launch"); err != nil {
			return err
		}
	} else {
		var b readiness.Batch
		b.Downloader("")
		if err = l.ops.Batch(l.ctx, l.target(), b); err != nil {
			return l.refuse("stale managed downloader settings remain")
		}
	}
	if mode == "reuse" {
		l.reconcile()
	}
	if l.forwarding {
		if err = l.startForwarding(); err != nil {
			return err
		}
	}
	if l.setupID != "" {
		if err = l.setup(); err != nil {
			return err
		}
		l.reconcile()
		if l.forwarding && l.forwardHealth(false) != nil {
			return l.refuse("host forwarding is unavailable after home setup")
		}
	}
	if l.git != "" {
		return l.ops.GitSession(l.ctx, l.target())
	}
	return nil
}

func (l *launch) realSelectPort() (string, error) {
	port, err := sshport.Select(l.ctx, l.engine, l.dir, os.Stderr)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(port), nil
}

func (l *launch) realAvailable() (bool, error) { return sshport.Available(l.port) }

package commands

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/configuration"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"github.com/francoisnt/jailbox/internal/configapi"
)

const relaunch = "Repeat your original launch with the intended settings, including any --config selection. Machine callers use 'jailcore up' only with the matching machine environment."
const attachAdvice = "First check that your settings match the launch policy. Use the same file and --config selection for jailbox exec and jailbox shell. Machine callers must supply an environment with the same protections and editor hosts. "
const resetAdvice = "Save needed home files first, then run 'jailbox reset'. " + resetWarning

// networkRoute selects the development network and optional egress proxy.
type networkRoute struct {
	network, proxyIP, proxyURL string
}

// resourceState records container status and the home retention policy for reuse and recovery.
type resourceState struct {
	dev, proxy, retention string
}

type sandbox struct {
	*machine
	configuration.Config
	snapshot             compatibility.Snapshot
	policy               configuration.Policy
	build                configuration.Build
	git                  string
	digest               string
	port                 string
	route                networkRoute
	state                resourceState
	proof                *readiness.Proof
	recovery, converging bool
}

func (s *sandbox) mode() string {
	if s.git == "" {
		return "off"
	}
	return s.Scalars["GIT_RELAY"]
}

func (s *sandbox) source() string {
	if s.git == "" {
		return s.project
	}
	return s.paths.relay + "/clone"
}

func (s *sandbox) egress() bool { return len(s.Arrays["EGRESS_ALLOW"]) != 0 }

func (s *sandbox) label() string { return "jailbox.config-digest=" + s.digest }

func (m *machine) load(mode string) (*sandbox, error) {
	if mode == "launch" {
		if err := require("podman"); err != nil {
			return nil, err
		}
	}
	config, err := configuration.Load(os.Environ())
	if err != nil {
		return nil, err
	}
	if mode != "validate" {
		if err = require("podman", "ssh", "ssh-keygen"); err != nil {
			return nil, err
		}
	}
	if err = configuration.Boundary(m.project, os.Getenv("HOME"), strings.TrimSuffix(m.paths.dir, "/projects/"+m.id)); err != nil {
		return nil, err
	}
	if m.checkVersion {
		if err := podman.CheckVersion(m.ctx, m.engine); err != nil {
			podman.WriteDiagnostics(os.Stderr, err)
			return nil, err
		}
	}
	return &sandbox{machine: m, Config: config, route: networkRoute{network: m.names.Network}}, nil
}

func (s *sandbox) detect(launch bool) error {
	var err error
	if s.Scalars["GIT_RELAY"] != "off" {
		s.git, err = gitrelay.Select(s.ctx, s.project)
		if err != nil {
			return err
		}
	}
	if err = s.CheckReadonly(s.project, s.git != ""); err != nil {
		return err
	}
	if paths := s.Arrays["HIDDEN_PATHS"]; launch && len(paths) > 0 {
		if err = gitrelay.ValidateHiddenPaths(s.ctx, s.git, s.project, "", paths); err != nil {
			return err
		}
	}
	if s.git != "" && strings.HasPrefix(s.program+"/", s.project+"/") {
		return errors.New("the jailbox installation must be outside the forwarded project tree")
	}
	return nil
}

func (s *sandbox) resolve(mode string) error {
	p, err := s.Resolve(s.project, mode, s.build.Input, s.git != "")
	s.policy = p
	return err
}

func validate(m *machine, _ []string) error {
	s, err := m.load("validate")
	if err != nil {
		return err
	}
	if err = s.detect(true); err != nil {
		return err
	}
	if s.git != "" {
		if err = gitrelay.ValidateRemotes(s.ctx, s.git, s.project); err != nil {
			return err
		}
	}
	s.build, err = s.Build(s.project, "build")
	if err != nil {
		return err
	}
	if err = s.resolve("initialize"); err != nil {
		return err
	}
	if s.git != "" {
		if _, err = s.describe(); err != nil {
			return err
		}
	}
	_, err = fmt.Println("Configuration and local launch inputs are valid; sandbox health and build success were not checked.")
	return err
}

func (s *sandbox) observe(attach bool) error {
	s.snapshot = compatibility.Observe(s.ctx, s.engine, s.names, compatibility.FullInventory)
	for _, target := range s.targets() {
		if target.Kind == "volume" {
			continue
		} // checkHome validates retention metadata separately.
		kind, name := target.Kind, target.Name
		entries := s.snapshot.Networks
		if kind == "container" {
			entries = s.snapshot.Containers
		}
		if row, ok := entries[name]; !ok || row.Error != "" {
			return fmt.Errorf("could not determine whether %s '%s' exists with Podman; resolve the inspection failure before choosing recovery", kind, name)
		}
	}
	return s.checkHome(attach)
}

func (s *sandbox) checkHome(attach bool) error {
	s.state.retention = ""
	v, err := podman.Decode[podman.Volume](s.snapshot.Volumes[s.names.Home])
	if err != nil || v != nil && !v.Labels.Set {
		return fmt.Errorf("could not inspect retention metadata for home '%s'; resolve the inspection failure before choosing recovery", s.names.Home)
	}
	if v == nil {
		return nil
	}
	policy := podman.Retention(v.Labels.Value)
	s.state.retention = policy
	generation, set := v.Labels.Value["jailbox.home-generation"]
	if !set {
		generation = "plain"
	}
	container := "absent"
	if s.snapshot.Containers[s.names.Dev].Data != nil {
		container = "present"
	}
	result, err := resources.CheckHome(s.ctx, resources.Home{
		Dir: s.paths.dir, Policy: policy, Generation: generation,
		Container: container, Requested: s.Scalars["EPHEMERAL_HOME"],
	})
	if err != nil {
		return err
	}
	prefix := "home '" + s.names.Home + "' "
	check := ""
	if attach {
		check = attachAdvice
	}
	switch result {
	case "ok":
		return nil
	case "pending":
		advice := "The persistent home is retained. Fix any setup problem. " + resetAdvice
		if policy == "true" {
			advice = "Fix any setup problem and run 'jailbox stop' to delete the recorded ephemeral home."
		}
		return errors.New(prefix + "has pending or unverified setup; refusing launch and attachment. " + advice + " " + relaunch)
	case "corrupt":
		return errors.New(prefix + "has corrupt retention metadata; refusing reuse. Fix any setup problem. " + resetAdvice + " " + relaunch)
	case "persistent":
		return errors.New(prefix + "is persistent; refusing a change to ephemeral. " + check + "Set EPHEMERAL_HOME=false (JAILBOX_CONFIG_EPHEMERAL_HOME=false for machine callers) to retain it and skip new-home setup. Want a fresh home instead? " + resetAdvice + " Then keep ephemeral mode enabled for the new home. " + relaunch)
	case "ephemeral":
		return errors.New(prefix + "is ephemeral. " + check + "Keep EPHEMERAL_HOME=true to retain it or run 'jailbox stop' (deletes the recorded ephemeral home) to change to persistent. " + relaunch)
	case "orphaned":
		return errors.New(prefix + "is an orphaned ephemeral home; run 'jailbox stop' (deletes the recorded ephemeral home). " + relaunch)
	}
	return errors.New("invalid home inspection result")
}

func (s *sandbox) stopAdvice() string {
	text := "Run 'jailbox stop' to remove containers, networks and SSH credentials. "
	switch s.state.retention {
	case "true":
		text += "It deletes the recorded ephemeral home. "
	case "false":
		text += "It preserves the persistent home. "
	}
	return text + relaunch
}

func (s *sandbox) refuse(reason string) error {
	if s.converging {
		return errors.New("sandbox convergence failed after startup or synchronization began: " + reason + ". Sandbox state may have changed; cleanup and retained-resource reporting follow.")
	}
	return errors.New("refusing sandbox reuse: " + reason + ". " + s.stopAdvice())
}

func (s *sandbox) problem(err error) error {
	var refusal compatibility.Refusal
	var ssh compatibility.SSHRefusal
	if errors.As(err, &refusal) {
		return s.refuse(err.Error())
	}
	if errors.As(err, &ssh) {
		return fmt.Errorf("SSH generation %s. Run 'jailbox stop'. It keeps persistent homes and deletes ephemeral homes. %s", ssh, relaunch)
	}
	return err
}

func configNames(env []string) string {
	var names []string
	for _, key := range configapi.ScalarKeys {
		for _, entry := range env {
			if strings.HasPrefix(entry, "JAILBOX_CONFIG_"+key+"=") {
				names = append(names, "JAILBOX_CONFIG_"+key)
			}
		}
	}
	for _, key := range configapi.ArrayKeys {
		prefix := "JAILBOX_CONFIG_" + key
		for _, entry := range env {
			name, _, _ := strings.Cut(entry, "=")
			index, ok := strings.CutPrefix(name, prefix+"_")
			n, err := strconv.Atoi(index)
			if name == prefix || ok && err == nil && n >= 0 && strconv.Itoa(n) == index {
				names = append(names, name)
			}
		}
	}
	context := "Current invocation has no recognized JAILBOX_CONFIG_* environment variables."
	if len(names) > 0 {
		context = "Current invocation configuration names: " + strings.Join(names, ", ")
	}
	return context + "\nThis is current-side context only; it cannot identify which launch-side key differed. Attachment requires the same effective policy, not the same provenance."
}

func (s *sandbox) inspect(mode string) error {
	var err error
	s.build, err = s.Build(s.project, mode)
	if err != nil {
		return err
	}
	s.digest, err = s.Digest(version, s.git != "", s.build.Path)
	if err != nil {
		return err
	}
	if err = s.snapshot.CheckDigest(s.digest, s.names); err != nil {
		var refusal compatibility.Refusal
		if !errors.As(err, &refusal) {
			return err
		}
		guidance := "To recreate containers and networks, run 'jailbox stop'."
		if s.state.retention == "true" {
			guidance += " Stop deletes the recorded ephemeral home."
		} else if s.state.retention == "false" {
			guidance += " Stop preserves the persistent home."
		}
		if mode == "attach" {
			guidance = attachAdvice + guidance
		}
		guidance += " " + relaunch
		if mode == "attach" {
			guidance += "\n" + configNames(os.Environ())
		}
		return fmt.Errorf("refusing to reuse project resources that do not match this configuration and jailbox version: %s. %s", err, guidance)
	}
	s.state.dev, err = s.snapshot.State(s.names.Dev)
	if err != nil {
		return s.problem(err)
	}
	s.state.proxy, err = s.snapshot.State(s.names.Proxy)
	if err != nil {
		return s.problem(err)
	}
	subnet, err := s.snapshot.Network(s.names, s.egress())
	if err != nil {
		return s.problem(err)
	}
	if s.egress() {
		s.route.network = s.names.Network + "-internal"
		if subnet != "" {
			if err = s.setProxy(subnet); err != nil {
				return err
			}
		}
	}
	if err = resources.CheckState(s.ctx, s.paths.dir); err != nil {
		return err
	}
	if s.state.dev == "absent" {
		err = resources.RequireNoSSH(s.ctx, s.paths.dir)
	} else {
		port, e := s.snapshot.Port(s.names.Dev)
		if e != nil {
			return s.problem(e)
		}
		s.port = strconv.Itoa(port)
		err = s.ops.Resume(s.ctx, s.snapshot, s.credentials())
	}
	if err != nil {
		return fmt.Errorf("%w\n%s", err, s.stopAdvice())
	}
	setupMode := "mounted"
	if mode == "launch" && s.state.dev != "running" {
		setupMode = "bind"
		if s.state.dev == "absent" && s.state.retention == "" {
			setupMode = "initialize"
		}
	}
	if err = s.resolve(setupMode); err != nil {
		return err
	}
	return s.structure()
}

func (s *sandbox) credentials() resources.Credentials {
	return resources.Credentials{Dir: s.paths.dir, Host: s.names.Dev, Port: s.port, User: "jailbox", Proxy: s.route.proxyURL}
}

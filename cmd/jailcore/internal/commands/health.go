package commands

import (
	"errors"
	"fmt"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/compatibility"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/readiness"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

func (s *sandbox) setProxy(subnet string) error {
	ip, err := resources.ProxyIP(s.ctx, subnet)
	if err != nil {
		return err
	}
	s.route.proxyIP = ip
	s.route.proxyURL = "http://" + ip + ":" + configapi.ProxyPort
	return nil
}

func (s *sandbox) proxyFiles(subnet string) resources.ProxyFiles {
	return resources.ProxyFiles{Filter: s.paths.dir + "/tinyproxy-filter", Conf: s.paths.dir + "/tinyproxy.conf", Subnet: subnet, Hosts: s.Arrays["EGRESS_ALLOW"]}
}

func (s *sandbox) structure() error {
	for _, name := range []string{s.names.Dev, s.names.Proxy} {
		row, ok := s.snapshot.Containers[name]
		if !ok || row.Error != "" || row.Data == nil && (s.converging && (name == s.names.Dev || s.egress())) {
			return fmt.Errorf("could not determine whether container '%s' exists with Podman", name)
		}
		if row.Data == nil {
			continue
		}
		if name == s.names.Dev {
			mask := resources.Config{Remote: remote, Hidden: s.policy.Hidden}.Mask()
			err := s.snapshot.CheckDevelopment(compatibility.Development{
				Name: name, Network: s.route.network, Source: s.source(), Remote: remote, Home: "/home/jailbox", Volume: s.names.Home,
				Writable: s.policy.Writable, Generation: s.paths.generation, Proxy: s.route.proxyURL, Mask: mask, ReadOnly: s.policy.ReadOnly, Write: s.policy.Write,
			})
			if err != nil {
				return s.problem(err)
			}
		} else {
			if err := s.snapshot.CheckProxyNetwork(compatibility.ProxyNetwork{
				Name: name, Internal: s.route.network, External: s.names.Network + "-external", IP: s.route.proxyIP,
			}); err != nil {
				return s.problem(err)
			}
			n, err := podman.Decode[podman.Network](s.snapshot.Networks[s.route.network])
			if err != nil || n == nil || len(n.Subnets) != 1 {
				return errors.New("could not inspect proxy subnet")
			}
			files := s.proxyFiles(n.Subnets[0].Subnet)
			if err = s.validation(files.Check(s.ctx)); err != nil {
				return err
			}
			if err = s.snapshot.CheckProxy(compatibility.ProxyFiles{Name: name, Filter: files.Filter, Conf: files.Conf}); err != nil {
				return s.problem(err)
			}
		}
	}
	return nil
}

const forwardingFailure = "host forwarding is unavailable for the current container generation and may be reconnecting. Retry first. If it stays unavailable, recreate the sandbox"

func (s *sandbox) validation(err error) error {
	switch e := err.(type) {
	case resources.LocalProblem, resources.StaleDownloader:
		if s.converging {
			return s.refuse(e.Error())
		}
		if _, stale := e.(resources.StaleDownloader); stale {
			return errors.New(e.Error() + ". " + relaunch)
		}
		return e
	}
	if errors.Is(err, resources.ErrProof) {
		return s.refuse(forwardingFailure)
	}
	return s.problem(err)
}

func (s *machine) target() readiness.Target {
	return readiness.Target{Config: s.paths.ssh, Host: s.names.Dev, Release: version}
}

func (s *sandbox) session(check resources.Session) error {
	check.Remote = remote
	check.Proxy = s.route.proxyURL
	check.Source = s.source()
	check.Project = s.project
	check.Setup = hostinputs.SetupScripts{Recipient: s.Scalars["HOME_SETUP_SCRIPT"], Provider: s.Scalars["SETUP_INPUT_SCRIPT"]}
	check.Writable, check.Write, check.Hidden, check.ReadOnly = s.policy.Writable, s.policy.Write, s.policy.Hidden, s.policy.ReadOnly
	return s.validation(s.ops.Session(s.ctx, s.target(), check))
}

func (s *sandbox) proxyReady() error {
	return s.validation(s.ops.ProxyReady(s.ctx, version, resources.ProxyProbe{
		Gateway: s.snapshot.Gateway(s.names.Proxy, s.names.Network+"-external"),
		Name:    s.names.Proxy, URL: s.route.proxyURL, Hosts: s.Arrays["EGRESS_ALLOW"],
	}))
}

func (s *sandbox) checkEgress(phase string) error {
	return s.validation(s.ops.Egress(s.ctx, s.target(), resources.Egress{Phase: phase, State: s.state.proxy, URL: s.route.proxyURL, Allowed: s.Arrays["EGRESS_ALLOW"]}))
}

func (s *sandbox) health(attach bool) error {
	if s.state.dev == "running" {
		if err := s.session(resources.Session{Mode: "full", Proof: s.proof, CheckDisabled: attach && !s.egress()}); err != nil {
			return err
		}
	}
	if s.state.proxy == "running" {
		if err := s.proxyReady(); err != nil {
			return err
		}
		if s.state.dev == "running" {
			if attach {
				return s.checkEgress("attach")
			}
			return s.checkEgress("preflight")
		}
	}
	return nil
}

func (m *machine) attach() (*sandbox, error) {
	s, err := m.load("attach")
	if err != nil {
		return nil, err
	}
	if err = s.observe(true); err != nil {
		return nil, err
	}
	if s.snapshot.Containers[s.names.Dev].Data == nil {
		return nil, errors.New("development sandbox is absent. " + relaunch)
	}
	if err = resources.CheckPath(s.ctx, s.paths.dir); err != nil {
		return nil, err
	}
	if err = s.detect(false); err != nil {
		return nil, err
	}
	if err = s.inspect("attach"); err != nil {
		return nil, err
	}
	if s.state.dev != "running" {
		return nil, fmt.Errorf("development sandbox is %s. %s", s.state.dev, relaunch)
	}
	if s.egress() && s.state.proxy != "running" {
		return nil, fmt.Errorf("proxy is %s. %s", s.state.proxy, relaunch)
	}
	if err = s.checkForwarding(); err != nil {
		return nil, err
	}
	return s, s.health(true)
}

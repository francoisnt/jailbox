package commands

import (
	"errors"
	"fmt"

	"github.com/francoisnt/jailbox/host/core/internal/compatibility"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/host/core/internal/readiness"
	"github.com/francoisnt/jailbox/host/core/internal/resources"
	"github.com/francoisnt/jailbox/internal/configapi"
)

func (s *sandbox) setProxy(subnet string) error {
	ip, err := resources.ProxyIP(s.ctx, subnet)
	if err != nil {
		return err
	}
	s.ip = ip
	s.url = "http://" + ip + ":" + configapi.ProxyPort
	return nil
}

func (s *sandbox) proxyFiles(subnet string) resources.ProxyFiles {
	return resources.ProxyFiles{Template: s.root + "/container/tinyproxy/tinyproxy.conf", Filter: s.dir + "/tinyproxy-filter", Conf: s.dir + "/tinyproxy.conf", Subnet: subnet, Hosts: s.Arrays["EGRESS_ALLOW"]}
}

func (s *sandbox) structure() error {
	for _, name := range []string{s.dev, s.proxy} {
		row, ok := s.snapshot.Containers[name]
		if !ok || row.Error != "" || row.Data == nil && (s.converging && (name == s.dev || s.egress())) {
			return fmt.Errorf("could not determine whether container '%s' exists with Podman", name)
		}
		if row.Data == nil {
			continue
		}
		if name == s.dev {
			mask := resources.Config{Remote: remote, Hidden: s.policy.Hidden}.Mask()
			err := s.snapshot.CheckDevelopment(compatibility.Development{
				Name: name, Network: s.networkName, Source: s.source(), Remote: remote, Home: "/home/jailbox", Volume: s.home,
				Writable: s.policy.Writable, Generation: s.generation, Proxy: s.url, Mask: mask, ReadOnly: s.policy.ReadOnly, Write: s.policy.Write,
			})
			if err != nil {
				return s.problem(err)
			}
		} else {
			if err := s.snapshot.CheckProxyNetwork(compatibility.ProxyNetwork{Name: name, Internal: s.networkName, External: s.network + "-external", IP: s.ip}); err != nil {
				return s.problem(err)
			}
			n, err := podman.Decode[podman.Network](s.snapshot.Networks[s.networkName])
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
	return readiness.Target{Config: s.ssh, Host: s.dev, Release: version}
}

func (s *sandbox) session(check resources.Session) error {
	check.Remote, check.Proxy, check.Source, check.Project = remote, s.url, s.source(), s.project
	check.Setup, check.Provider = s.Scalars["HOME_SETUP_SCRIPT"], s.Scalars["SETUP_INPUT_SCRIPT"]
	check.Writable, check.Write, check.Hidden, check.ReadOnly = s.policy.Writable, s.policy.Write, s.policy.Hidden, s.policy.ReadOnly
	return s.validation(s.ops.Session(s.ctx, s.target(), check))
}

func (s *sandbox) proxyReady() error {
	return s.validation(s.ops.ProxyReady(s.ctx, version, resources.ProxyProbe{Gateway: s.snapshot.Gateway(s.proxy, s.network+"-external"), Name: s.proxy, URL: s.url, Hosts: s.Arrays["EGRESS_ALLOW"]}))
}

func (s *sandbox) checkEgress(phase string) error {
	return s.validation(s.ops.Egress(s.ctx, s.target(), resources.Egress{Phase: phase, State: s.proxyState, URL: s.url, Allowed: s.Arrays["EGRESS_ALLOW"]}))
}

func (s *sandbox) health(attach bool) error {
	if s.devState == "running" {
		if err := s.session(resources.Session{Mode: "full", Proof: s.proof, CheckDisabled: attach && !s.egress()}); err != nil {
			return err
		}
	}
	if s.proxyState == "running" {
		if err := s.proxyReady(); err != nil {
			return err
		}
		if s.devState == "running" {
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
	if s.snapshot.Containers[s.dev].Data == nil {
		return nil, errors.New("development sandbox is absent. " + relaunch)
	}
	if err = resources.CheckPath(s.ctx, s.dir); err != nil {
		return nil, err
	}
	if err = s.detect(false); err != nil {
		return nil, err
	}
	if err = s.inspect("attach"); err != nil {
		return nil, err
	}
	if s.devState != "running" {
		return nil, fmt.Errorf("development sandbox is %s. %s", s.devState, relaunch)
	}
	if s.egress() && s.proxyState != "running" {
		return nil, fmt.Errorf("proxy is %s. %s", s.proxyState, relaunch)
	}
	if err = s.checkForwarding(); err != nil {
		return nil, err
	}
	return s, s.health(true)
}

package commands

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/host/core/internal/resources"
)

func (s *sandbox) setProxy(subnet string) error {
	ip, err := s.query("proxy-ip", subnet)
	if err != nil {
		return err
	}
	s.ip = ip
	s.url = "http://" + ip + ":8888"
	return nil
}

func (s *sandbox) proxyFiles(operation, subnet string) error {
	args := append([]string{s.root + "/container/tinyproxy/tinyproxy.conf", s.dir + "/tinyproxy-filter", s.dir + "/tinyproxy.conf", subnet}, s.Arrays["EGRESS_ALLOW"]...)
	if operation == "proxy-check" {
		return s.validation(s.query(operation, args...))
	}
	return s.do(operation, args...)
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
			args := []string{name, s.networkName, "", "", "development", s.source(), remote, "/home/jailbox", s.home, strconv.FormatBool(s.policy.Writable), s.generation, s.generation + "/server", s.url, mask, strconv.Itoa(len(s.policy.ReadOnly))}
			args = append(args, s.policy.ReadOnly...)
			args = append(args, s.policy.Write...)
			if err := s.snapshot.Check(args...); err != nil {
				return s.problem(err)
			}
		} else {
			if err := s.snapshot.Check(name, s.networkName, s.network+"-external", s.ip, "structure"); err != nil {
				return s.problem(err)
			}
			n, err := podman.Decode[podman.Network](s.snapshot.Networks[s.networkName])
			if err != nil || n == nil || len(n.Subnets) != 1 {
				return errors.New("could not inspect proxy subnet")
			}
			if err = s.proxyFiles("proxy-check", n.Subnets[0].Subnet); err != nil {
				return err
			}
			if err = s.snapshot.Check(name, "", "", "", "proxy", s.dir+"/tinyproxy-filter", s.dir+"/tinyproxy.conf"); err != nil {
				return s.problem(err)
			}
		}
	}
	return nil
}

const forwardingFailure = "host forwarding is unavailable for the current container generation and may be reconnecting. Retry first. If it stays unavailable, recreate the sandbox"

func (s *sandbox) validation(result string, err error) error {
	if err != nil {
		return err
	}
	kind, detail, _ := strings.Cut(result, " ")
	switch kind {
	case "ok":
		return nil
	case "proof":
		return s.refuse(forwardingFailure)
	case "refuse":
		return s.refuse(detail)
	case "local", "downloader":
		if s.converging {
			return s.refuse(detail)
		}
		if kind == "downloader" {
			detail += ". " + relaunch
		}
		return errors.New(detail)
	}
	return errors.New("invalid validation reply")
}

func (s *sandbox) session(mode string, steps ...string) error {
	args := []string{s.ssh, s.dev, s.root + "/container/checks/validate-session.sh", mode, remote, s.url, strconv.FormatBool(s.policy.Writable), s.source(), s.project, s.Scalars["HOME_SETUP_SCRIPT"], s.Scalars["SETUP_INPUT_SCRIPT"]}
	for _, paths := range [][]string{s.policy.Write, s.policy.Hidden, s.policy.ReadOnly} {
		args = append(args, strconv.Itoa(len(paths)))
		args = append(args, paths...)
	}
	return s.validation(s.query("session", append(args, steps...)...))
}

func (s *sandbox) proxyReady() error {
	gateway := s.snapshot.Gateway(s.proxy, s.network+"-external")
	return s.validation(s.query("proxy-ready", append([]string{s.root + "/container/checks", gateway, s.proxy, s.url}, s.Arrays["EGRESS_ALLOW"]...)...))
}

func (s *sandbox) checkEgress(phase string) error {
	return s.validation(s.query("egress", append([]string{s.ssh, s.dev, phase, s.proxyState, s.url}, s.Arrays["EGRESS_ALLOW"]...)...))
}

func (s *sandbox) batch(steps ...string) error {
	result, err := s.ops.Batch(s.ctx, version, append([]string{s.ssh, s.dev}, steps...))
	if err != nil {
		return err
	}
	if result != "ok" {
		return errors.New("validation failed")
	}
	return nil
}

func (s *sandbox) health(attach bool) error {
	if s.devState == "running" {
		steps := s.proof
		if attach && !s.egress() {
			steps = append(steps, "downloader", "1", "check-disable")
		}
		if err := s.session("full", steps...); err != nil {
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
	if err = s.do("state-path", s.dir); err != nil {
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

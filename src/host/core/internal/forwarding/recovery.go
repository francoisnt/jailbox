package forwarding

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/host/core/internal/gitrelay"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

type recoveryBehavior uint8

const (
	unclassified recoveryBehavior = iota
	nonrecoverable
	noOutstandingWork
	drainRequired
)

// Request dispatch and recovery use the same declarations. Adding an
// accepted request type without a recovery decision blocks recovery.
type requestDeclaration struct {
	handle   func(context.Context, net.Conn, []byte, manifest, string, time.Duration) error
	enabled  func(hostPolicy, relay bool) bool
	recovery recoveryBehavior
	drain    func(context.Context, string, io.Writer) error
}

var requestTypes = map[byte]requestDeclaration{
	'P': {
		handle: func(_ context.Context, conn net.Conn, payload []byte, saved manifest, generation string, _ time.Duration) error {
			return probeRequest(conn, payload, saved, generation)
		},
		enabled:  func(_, _ bool) bool { return true },
		recovery: noOutstandingWork,
	},
	'D': {
		handle:   commandRequest,
		enabled:  func(hostPolicy, _ bool) bool { return hostPolicy },
		recovery: nonrecoverable,
	},
	'R': {
		handle: func(ctx context.Context, conn net.Conn, payload []byte, saved manifest, _ string, _ time.Duration) error {
			return relayRequest(ctx, conn, payload, saved)
		},
		enabled:  func(_, relay bool) bool { return relay },
		recovery: drainRequired,
		drain: func(ctx context.Context, stateRoot string, diagnostics io.Writer) error {
			return gitrelay.Quiesce(ctx, filepath.Join(stateRoot, "git-relay"), diagnostics)
		},
	},
}

func activeRequestTypes(hostPolicy, relay bool) ([]string, error) {
	var active []string
	for kind, declaration := range requestTypes {
		if declaration.handle == nil || declaration.enabled == nil ||
			(declaration.recovery != nonrecoverable && declaration.recovery != noOutstandingWork &&
				declaration.recovery != drainRequired) ||
			(declaration.drain != nil) != (declaration.recovery == drainRequired) {
			return nil, errors.New("forwarding request type has no recovery declaration")
		}
		if declaration.enabled(hostPolicy, relay) {
			active = append(active, string(kind))
		}
	}
	slices.Sort(active)
	return active, nil
}

func recoveryDrains(saved manifest, policy []byte, hostPolicy bool, git, project, expectedHash string) ([]string, error) {
	active, err := activeRequestTypes(hostPolicy, git != "")
	if err != nil {
		return nil, err
	}
	var drains []string
	for _, kind := range saved.ActiveRequests {
		if len(kind) != 1 {
			return nil, errors.New("unknown recorded forwarding request type")
		}
		declaration, ok := requestTypes[kind[0]]
		if !ok || declaration.recovery == unclassified {
			return nil, errors.New("unknown recorded forwarding request type")
		}
		switch declaration.recovery {
		case nonrecoverable:
			return nil, errors.New("previous forwarding included nonrecoverable host commands")
		case drainRequired:
			drains = append(drains, kind)
		}
	}
	if hostPolicy || len(policy) != 0 || len(saved.Executables) != 0 {
		return nil, errors.New("host command forwarding requires a restart. " + forwardproto.Recovery)
	}
	if !slices.Equal(saved.ActiveRequests, active) || len(active) == 0 ||
		string(saved.Project) != project || string(saved.RelayGit) != git ||
		saved.Hash != expectedHash || hash(policy) != expectedHash || len(saved.ProbeKey) != 32 {
		return nil, errors.New("forwarding recovery state is missing or incompatible")
	}
	return drains, nil
}

func recoveryPlan(state string, hostPolicy bool, git, project, expectedHash string) (string, error) {
	if err := inspectState(state); err != nil {
		return "", err
	}
	saved, err := loadManifest()
	if err != nil {
		return "", err
	}
	policy, err := os.ReadFile(policyFile)
	if err != nil {
		return "", err
	}
	drains, err := recoveryDrains(saved, policy, hostPolicy, git, project, expectedHash)
	return strings.Join(drains, " "), err
}

func drainRequest(ctx context.Context, stateRoot, kind string, diagnostics io.Writer) error {
	if len(kind) != 1 {
		return errors.New("unknown forwarding drain type")
	}
	declaration, ok := requestTypes[kind[0]]
	if !ok || declaration.recovery != drainRequired || declaration.drain == nil {
		return errors.New("forwarding request type has no drain declaration")
	}
	return declaration.drain(ctx, stateRoot, diagnostics)
}

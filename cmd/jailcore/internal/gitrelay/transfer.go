package gitrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"golang.org/x/sys/unix"
)

// ExitStatus reports a completed relay operation's exit code. Its message has
// already reached the client through the Git protocol.
type ExitStatus int

func (status ExitStatus) Error() string { return fmt.Sprintf("exit status %d", int(status)) }

const (
	relayDirVariable    = "JAILBOX_GIT_RELAY_DIR"
	relayRemoteVariable = "JAILBOX_GIT_RELAY_REMOTE"
	hookEnvironmentFile = "jailbox-hook-environment"
)

func (state StateLayout) hooksPath() string { return filepath.Join(state.root, "hooks") }

// refuseTransfer answers a Git client with one protocol error, which Git
// shows as "fatal: remote error: <message>".
func refuseTransfer(output io.Writer, err error) error {
	var inspection cacheInspectionError
	if errors.As(err, &inspection) {
		err = errors.New("Git relay cache unavailable; check the relay on the host (docs/development.md#relay-cache-recovery)")
	}
	if writeErr := writePacket(output, "ERR "+protocolMessage(storageError(err).Error())); writeErr != nil {
		return writeErr
	}
	return ExitStatus(128)
}

// Transfer serves one sandbox fetch or push for a host remote. Sandbox input
// selects only the service and a remote name the launch recorded. Everything
// else comes from the launch manifest. The mirror lock covers the refresh,
// the transfer, the push hook and its upstream push.
func Transfer(ctx context.Context, relayDir, remote, service string, input io.Reader, output, diagnostics io.Writer, haves ...string) error {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return refuseTransfer(output, err)
	}
	m, err := state.readActiveManifest()
	if err != nil {
		return refuseTransfer(output, err)
	}
	authorization, err := m.authorization()
	if err == nil {
		err = authorization.Check(remote, service)
	}
	if err != nil {
		return refuseTransfer(output, err)
	}
	if remote == forwardproto.CheckRemote {
		return state.checkTransfer(ctx, m, service, input, output, diagnostics, strings.Fields(strings.Join(haves, " ")))
	}
	lock, err := state.CacheLock(ctx, MirrorCache, remote, func(message string) {
		if message == "" {
			message = fmt.Sprintf("jailbox: waiting for another Git operation on host remote %s", remote)
		}
		fmt.Fprintln(diagnostics, message)
	})
	if err != nil {
		return refuseTransfer(output, err)
	}
	defer lock.Close()
	ctx = superviseTransfers(ctx, lock)
	mirror, err := state.CachePath(MirrorCache, remote)
	if err == nil {
		err = state.ensureActiveMirror(ctx, m, remote, mirror)
	}
	if err != nil {
		return refuseTransfer(output, fmt.Errorf("the relay copy of host remote %s is unavailable: %w", remote, err))
	}
	// An interrupted prior push may have left private operation data.
	// Only the mirror lock holder may remove or create this file.
	snapshotPath := m.hookPath(mirror)
	if err := os.Remove(snapshotPath); err != nil && !os.IsNotExist(err) {
		return refuseTransfer(output, errors.New("could not clear the previous Git relay hook environment"))
	}
	up, err := newUpstream(ctx, m, state.hooksPath(), mirror, remote, os.Environ())
	if err != nil {
		return refuseTransfer(output, err)
	}
	push := service == "git-receive-pack"
	fetchURL, pushURL, network, err := up.addresses(ctx, m, push)
	if err == nil {
		err = state.refreshMirror(ctx, m, up, mirror, fetchURL, pushURL)
	}
	if err == nil && push && pushURL != fetchURL {
		err = up.verifyPushDestination(ctx, mirror, pushURL)
	}
	if err != nil {
		return refuseTransfer(output, err)
	}
	defer maintainPinnedCache(ctx, string(m.Git), mirror, diagnostics)
	// Protocol v0: the ext transport does not pass the client's version.
	var cmd *relayCommand
	if push {
		if err := writeHookEnvironment(snapshotPath, hookUpstream{Dir: []byte(up.dir), Env: toBytes(up.env), FetchURL: []byte(fetchURL), PushURL: []byte(pushURL), Network: network}); err != nil {
			return refuseTransfer(output, err)
		}
		defer func() {
			if err := os.Remove(snapshotPath); err != nil && !os.IsNotExist(err) {
				fmt.Fprintln(diagnostics, "jailbox: could not remove the private Git relay hook environment")
			}
		}()
		cmd = gitCommand(ctx, string(m.Git), mirror, "", "-c", "core.hooksPath="+state.hooksPath(),
			"-c", "receive.procReceiveRefs=refs/", "-c", "receive.advertisePushOptions=false", "-c", "receive.autogc=false",
			"-c", "gc.autoDetach=false", "-c", "maintenance.autoDetach=false", "receive-pack", mirror)
		cmd.Env = append(cmd.Env, relayDirVariable+"="+state.root, relayRemoteVariable+"="+remote)
	} else {
		cmd = gitCommand(ctx, string(m.Git), mirror, "", "-c", "uploadpack.allowAnySHA1InWant=false",
			"upload-pack", "--strict", mirror)
	}
	// Native protocol traffic carries Git's transfer results. Raw host
	// process diagnostics are not a relay diagnostic channel.
	cmd.Stdin, cmd.Stdout = input, output
	if err := cmd.runWrite(); err != nil {
		if errors.Is(err, unix.ENOSPC) {
			fmt.Fprintln(diagnostics, spaceAdvice)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return ExitStatus(exit.ExitCode())
		}
		return ExitStatus(1)
	}
	return nil
}

// refreshMirror publishes only finished views. The caller holds the
// mirror lock and has resolved the transport using the launch settings.
func (state StateLayout) refreshMirror(ctx context.Context, m LaunchManifest, up *upstream, mirror, fetchURL, pushURL string) error {
	view, err := readMirrorView(mirror)
	if err != nil {
		return err
	}
	address, err := up.addressFingerprint(ctx, fetchURL, pushURL)
	if err != nil {
		return err
	}
	if view != nil && view.Address != address {
		if err := state.recoverMirror(ctx, m, up.remote, mirror); err != nil {
			return err
		}
		view = nil
	}
	err = up.refresh(ctx, mirror, fetchURL, pushURL == "")
	if err != nil {
		broken, inspectErr := brokenHistory(ctx, string(m.Git), mirror)
		if inspectErr != nil {
			return inspectErr
		}
		if !broken {
			return err
		}
		// Recover only when the local object graph is damaged.
		if err = state.recoverMirror(ctx, m, up.remote, mirror); err != nil {
			return err
		}
		view = nil
		err = up.refresh(ctx, mirror, fetchURL, pushURL == "")
	}
	if err != nil {
		return err
	}
	if view == nil {
		return state.activateMirrorView(ctx, m, mirror, address)
	}
	return recordMirrorView(ctx, string(m.Git), mirror, address)
}

// hookUpstream is the private configuration prepared before advertising the
// mirror. The hook must not resolve project settings afresh.
type hookUpstream struct {
	// JSON byte fields preserve non-UTF-8 paths, URLs and environment values.
	Dir      []byte
	Env      [][]byte
	FetchURL []byte
	PushURL  []byte
	Network  string
}

// The file is private, fixed by the trusted mirror identity, and never
// published to a Git child before the writer has closed it. Its size is not
// subject to the kernel's limit on an individual environment string.
func writeHookEnvironment(path string, snapshot hookUpstream) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return writeFailure("could not prepare private Git relay hook environment", err)
	}
	writeErr := json.NewEncoder(file).Encode(snapshot)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return errors.New("could not write private Git relay hook environment; incomplete private data retained")
		}
		return writeFailure("could not write private Git relay hook environment", errors.Join(writeErr, closeErr))
	}
	return nil
}

func (m LaunchManifest) hookPath(mirror string) string {
	return filepath.Join(m.sessionDir(), filepath.Base(mirror)+"."+hookEnvironmentFile)
}
func hookEnvironment(path string) (hookUpstream, error) {
	var snapshot hookUpstream
	// Allow the entire executable environment, including JSON escaping.
	// The file is owned by the host, not the client.
	data, err := privatefile.Read(path, 64<<20)
	if err != nil || json.Unmarshal(data, &snapshot) != nil || !filepath.IsAbs(string(snapshot.Dir)) ||
		len(snapshot.FetchURL) == 0 || len(snapshot.PushURL) == 0 {
		return hookUpstream{}, errors.New("invalid Git relay hook environment")
	}
	for _, entry := range snapshot.Env {
		if strings.HasPrefix(string(entry), "JAILBOX_GIT_RELAY_") {
			return hookUpstream{}, errors.New("invalid Git relay hook environment")
		}
	}
	return snapshot, nil
}

func (state StateLayout) ensureActiveMirror(ctx context.Context, m LaunchManifest, remote, mirror string) error {
	replace, err := needsRepository(ctx, string(m.Git), mirror)
	if err != nil || !replace {
		return err
	}
	return state.recoverMirror(ctx, m, remote, mirror)
}

// Reinstall the immutable launch addresses after a cache recreation. A
// preparation failure leaves no partially configured cache to reuse.
func (state StateLayout) recoverMirror(ctx context.Context, m LaunchManifest, remote, mirror string) error {
	pin, err := acquireLock(ctx, mirror+".view.lock", unix.LOCK_EX, nil, nil)
	if err != nil {
		return err
	}
	defer pin.Close()
	if err := state.replaceDamagedCache(ctx, string(m.Git), m.checkout(), MirrorCache, remote, ""); err != nil {
		return err
	}
	if err := configureMirror(ctx, string(m.Git), mirror, m.sessionDir()); err != nil {
		return errors.Join(err, os.RemoveAll(mirror))
	}
	return nil
}

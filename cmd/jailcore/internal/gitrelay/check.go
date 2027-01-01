package gitrelay

import (
	"bytes"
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
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"golang.org/x/sys/unix"
)

const (
	checkHistoryFile = "jailbox-check-history"
	checkWaitLimit   = 10 * time.Second
	checkWorkLimit   = 90 * time.Second
	checkPackLimit   = 128 << 20
)

var errCheckTimeout = errors.New("the Git check exceeded 90 seconds. Use jailbox review on the host")

type checkHistory struct {
	Tips    []string
	Objects [][]byte
}

// Inherited pipes may use blocking reads that Close cannot interrupt.
// Only this reader consumes the pipe. Wait for readiness before each read
// so cancellation also releases the stdin copier awaited by receive-pack.
type checkPipe struct {
	ctx  context.Context
	file *os.File
}

func checkInput(ctx context.Context, input io.Reader) io.Reader {
	if file, ok := input.(*os.File); ok {
		return checkPipe{ctx, file}
	}
	return input
}

func (p checkPipe) Read(data []byte) (int, error) {
	fds := []unix.PollFd{{Fd: int32(p.file.Fd()), Events: unix.POLLIN}}
	for p.ctx.Err() == nil {
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n > 0 {
			return p.file.Read(data)
		}
	}
	return 0, p.ctx.Err()
}

func (state StateLayout) checkTransfer(ctx context.Context, m LaunchManifest, service string, input io.Reader, output, diagnostics io.Writer, haves []string) error {
	if service == "git-upload-pack" {
		return state.negotiateCheckTransfer(ctx, m, input, output)
	}
	wait, cancelWait := context.WithTimeout(ctx, checkWaitLimit)
	lock, err := state.CacheLock(wait, IncomingCache, "", nil)
	cancelWait()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.New("the Git relay is busy; retry the check")
		}
		return refuseTransfer(output, err)
	}
	defer lock.Close()
	if err := state.checkProject(m); err != nil {
		return refuseTransfer(output, err)
	}
	ctx, cancel := context.WithTimeoutCause(superviseTransfers(ctx, lock), checkWorkLimit, errCheckTimeout)
	defer cancel()
	refuse := func(err error) error {
		if context.Cause(ctx) == errCheckTimeout {
			err = errCheckTimeout
		}
		return refuseTransfer(output, err)
	}
	input = checkInput(ctx, input)
	git := string(m.Git)
	if err := state.ensureCache(ctx, git, m.checkout(), IncomingCache, ""); err != nil {
		return refuse(err)
	}
	incoming, err := state.CachePath(IncomingCache, "")
	if err != nil {
		return refuse(err)
	}
	mirrors, release, err := state.pinMirrorObjects(ctx, m)
	if err != nil {
		return refuse(err)
	}
	defer release()
	defer maintainPinnedCache(ctx, git, incoming, diagnostics)
	if len(haves) > forwardproto.CheckHaveLimit || slices.ContainsFunc(haves, func(id string) bool {
		return len(id) != len(m.Commit) || !validObjectID(id)
	}) {
		return refuse(errors.New("invalid Git check negotiation IDs"))
	}
	common, err := checkHaves(ctx, git, incoming, mirrors, haves)
	if err != nil {
		return refuse(err)
	}

	tips, objects, err := trustedReviewHistory(ctx, git, string(m.Project), string(m.Review), mirrors)
	if err != nil {
		return refuse(err)
	}
	if err := writeHistoryRecord(incoming, checkHistoryFile, checkHistory{Tips: tips, Objects: toBytes(objects)}); err != nil {
		return refuse(err)
	}
	defer func() {
		if err := os.Remove(filepath.Join(incoming, checkHistoryFile)); err != nil && !os.IsNotExist(err) {
			fmt.Fprintln(diagnostics, "jailbox: could not remove the private Git check history record")
		}
	}()

	var remoteTips, remoteObjects []string
	for _, mirror := range mirrors {
		remoteTips = append(remoteTips, mirror.View.Tips...)
		remoteObjects = append(remoteObjects, mirror.objectDirectory())
	}
	remoteTips = append(remoteTips, common...)
	slices.Sort(remoteTips)
	remoteTips = slices.Compact(remoteTips)
	// Incoming's review branches must never appear in the receive-pack
	// advertisement. Use an empty ref store over incoming's object store.
	receiver, err := os.MkdirTemp(state.root, ".check-receiver-")
	if err != nil {
		return refuse(writeFailure("could not create a private Git check receiver", err))
	}
	defer func() {
		if err := os.RemoveAll(receiver); err != nil {
			fmt.Fprintln(diagnostics, "jailbox: could not remove the temporary Git check receiver")
		}
	}()
	if err := gitCommand(ctx, git, receiver, "", "init", "--bare", "--template=", "--object-format="+gitObjectFormat(len(m.Commit))).runWrite(); err != nil {
		return refuse(writeFailure("could not prepare the Git check receiver", err))
	}
	cmd := gitCommand(withObjectDirectories(ctx, remoteObjects), git, receiver, "",
		"-c", "core.hooksPath="+state.hooksPath(),
		"-c", "receive.procReceiveRefs=refs/", "-c", "receive.advertisePushOptions=false", "-c", "receive.autogc=false",
		// Loose-object unpacking skips objects already in an alternate.
		// Keep the received pack in incoming so a resent object stays there.
		"-c", "receive.unpackLimit=0",
		"-c", fmt.Sprintf("receive.maxInputSize=%d", checkPackLimit), "receive-pack", receiver)
	cmd.Env = append(cmd.Env, relayDirVariable+"="+state.root, relayRemoteVariable+"="+forwardproto.CheckRemote,
		"GIT_OBJECT_DIRECTORY="+filepath.Join(incoming, "objects"))
	cmd.Stdin = io.LimitReader(input, checkPackLimit+(1<<20))
	cmd.Stdout = &checkAdvertisement{output: output, tips: remoteTips, idLength: len(m.Commit)}
	if err := cmd.runWrite(); err != nil {
		if errors.Is(err, unix.ENOSPC) {
			fmt.Fprintln(diagnostics, spaceAdvice)
		}
		if context.Cause(ctx) == errCheckTimeout {
			fmt.Fprintln(diagnostics, "jailbox:", errCheckTimeout)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() > 0 {
			return ExitStatus(exit.ExitCode())
		}
		return ExitStatus(1)
	}
	return nil
}

func (state StateLayout) negotiateCheckTransfer(ctx context.Context, m LaunchManifest, input io.Reader, output io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, checkWorkLimit)
	defer cancel()
	input = checkInput(ctx, input)
	incoming, err := state.CachePath(IncomingCache, "")
	if err != nil {
		return refuseTransfer(output, err)
	}
	// Git opens receive-pack before it negotiates. Negotiation only reads
	// objects, so pin their storage against GC and replacement without
	// taking the review lock held by that receive-pack.
	wait, cancelWait := context.WithTimeout(ctx, checkWaitLimit)
	lock, err := acquireLock(wait, incoming+".view.lock", unix.LOCK_SH, nil, nil)
	cancelWait()
	if err != nil {
		return refuseTransfer(output, errors.New("the Git relay is busy; retry the check"))
	}
	defer lock.Close()
	if err := requireBareRepository(ctx, string(m.Git), incoming); err != nil {
		return refuseTransfer(output, err)
	}
	mirrors, release, err := state.pinMirrorObjects(ctx, m)
	if err != nil {
		return refuseTransfer(output, err)
	}
	defer release()
	return negotiateCheck(ctx, string(m.Git), incoming, len(m.Commit), mirrors, input, output)
}

// Let Git stop connectivity checks at alternate refs. These can move
// independently of the pinned views. Discard every advertised ID and
// substitute only completed tips and verified client haves.
type checkAdvertisement struct {
	output       io.Writer
	tips         []string
	idLength     int
	pending      bytes.Buffer
	capabilities string
	done         bool
}

func (ad *checkAdvertisement) Write(data []byte) (int, error) {
	if ad.done {
		return ad.output.Write(data)
	}
	ad.pending.Write(data)
	for ad.pending.Len() >= 4 {
		size, err := packetSize(ad.pending.Bytes()[:4])
		if err != nil || size == 1 {
			return 0, errors.New("invalid Git check packet")
		}
		if size == 0 {
			if ad.capabilities == "" {
				return 0, errors.New("missing Git check capabilities")
			}
			if err := ad.advertise(); err != nil {
				return 0, err
			}
			ad.done = true
			// Forward the flush and any subsequent protocol traffic unchanged.
			if _, err := ad.pending.WriteTo(ad.output); err != nil {
				return 0, err
			}
			break
		}
		if int(size) > ad.pending.Len() {
			break
		}
		line := strings.TrimSuffix(string(ad.pending.Next(int(size))[4:]), "\n")
		if !ad.accept(line) {
			return 0, errors.New("invalid Git check advertisement")
		}
	}
	return len(data), nil
}

func (ad *checkAdvertisement) accept(line string) bool {
	ref, caps, first := strings.Cut(line, "\x00")
	id, name, _ := strings.Cut(ref, " ")
	if len(id) != ad.idLength || !validObjectID(id) || first != (ad.capabilities == "") {
		return false
	}
	if first {
		if caps == "" || strings.ContainsAny(caps, "\x00\r\n") {
			return false
		}
		ad.capabilities = caps
		if name == "capabilities^{}" {
			return zeroID(id)
		}
	}
	return name == ".have" && !zeroID(id)
}

func (ad *checkAdvertisement) advertise() error {
	if len(ad.tips) == 0 {
		return writePacket(ad.output, strings.Repeat("0", ad.idLength)+" capabilities^{}\x00"+ad.capabilities)
	}
	for i, tip := range ad.tips {
		line := tip + " .have"
		if i == 0 {
			line += "\x00" + ad.capabilities
		}
		if err := writePacket(ad.output, line); err != nil {
			return err
		}
	}
	return nil
}

func checkPushedHistory(ctx context.Context, state StateLayout, m LaunchManifest, commands []pushCommand) []string {
	results := make([]string, len(commands))
	incoming, err := state.CachePath(IncomingCache, "")
	var history checkHistory
	if err == nil {
		data, readErr := privatefile.Read(filepath.Join(incoming, checkHistoryFile), historyRecordLimit)
		if readErr != nil || json.Unmarshal(data, &history) != nil {
			err = errors.New("could not read the Git check's trusted history")
		}
	}
	if err != nil {
		for i := range results {
			results[i] = "the relay could not establish trusted history for this check"
		}
		return results
	}
	approvals := state.approvals(len(m.Commit))
	ctx = withObjectDirectories(ctx, toStrings(history.Objects))
	ctx = context.WithValue(ctx, checkInspectionKey{}, &inspectionBudget{outputLeft: 16 << 20})
	check := newHistoryCheck(ctx, string(m.Git), incoming, m.policy(), approvals)
	for i, command := range commands {
		if zeroID(command.New) {
			continue
		}
		checked, err := check.check(command.New, history.Tips)
		if errors.Is(err, errInspectionOutput) {
			results[i] = "the Git check exceeded 16 MiB of Git output. Use jailbox review on the host"
		} else if err != nil {
			results[i] = "the relay could not check the pushed history"
		} else if refused := checked.withOutcome(historyRefused); len(refused) != 0 {
			results[i] = forwardproto.CheckRefusal + protectionReason(refused)
		} else if needsApproval := checked.withOutcome(historyReviewRequired); len(needsApproval) != 0 {
			results[i] = forwardproto.CheckNeedsApproval + protectionReason(needsApproval)
		}
	}
	return results
}

package gitrelay

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

// RunReviewHelper implements the native read-only Git remote-helper protocol
// for the host review remote. It never accepts a command or repository path
// from Git's transfer stream. Each fetch refreshes the checked snapshot from
// a running sandbox, or rechecks the last branch snapshot when it is stopped.
func RunReviewHelper(ctx context.Context, args []string, directory, stateHome string, input io.Reader, output, diagnostics io.Writer) (resultErr error) {
	defer func() { resultErr = storageError(resultErr) }()
	if len(args) != 2 || !filepath.IsAbs(directory) || !filepath.IsAbs(stateHome) {
		return errors.New("invalid Git review remote invocation")
	}
	id := strings.TrimPrefix(args[1], "jailbox::")
	if !projectIDPattern.MatchString(id) {
		return errors.New("invalid Git review project identity")
	}
	state, err := OpenStateLayout(filepath.Join(stateHome, "jailbox", "projects", id, "git-relay"))
	if err != nil {
		return err
	}
	lock, err := state.CacheLock(ctx, ServedCache, "", reviewLockNotice(diagnostics))
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx = superviseTransfers(ctx, lock)
	receipt, err := state.ReadReviewReceipt()
	if err != nil || receipt == nil || receipt.Remote() != (ReviewRemote{Name: args[0], Address: "jailbox::" + id}) {
		return errors.New("Git review remote is not registered for this project")
	}
	project, err := filepath.EvalSymlinks(string(receipt.Project))
	if err != nil {
		return errors.New("host Git review checkout is unavailable")
	}
	m, err := state.readManifest()
	if err != nil {
		return err
	}
	git := string(m.Git)
	if atOrBelow(git, project) || atOrBelow(git, state.root) {
		return errors.New("unsafe host Git executable for review")
	}
	version, err := gitCommand(ctx, git, directory, "", "--version").Output()
	if err != nil || !relayGitSupported(version) {
		return errors.New("host Git 2.34 or newer is required for review")
	}
	top, err := gitCommand(ctx, git, directory, "", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return errors.New("could not identify host Git review checkout")
	}
	root, err := filepath.EvalSymlinks(strings.TrimSuffix(string(top), "\n"))
	if err != nil || root != project {
		return errors.New("Git review remote belongs to a different host checkout")
	}
	owned, err := ownsRemote(ctx, git, project, receipt.Remote())
	if err != nil || !owned {
		return errors.New("host Git review registration has changed")
	}
	reader := bufio.NewReader(input)
	for {
		line, err := reader.ReadString('\n')
		if err == io.EOF && line == "" {
			return nil
		}
		if err != nil {
			return errors.New("could not read Git review helper request")
		}
		switch line {
		case "capabilities\n":
			if _, err := io.WriteString(output, "connect\n\n"); err != nil {
				return err
			}
		case "connect git-receive-pack\n":
			return errors.New("the jailbox review remote is read-only")
		case "connect git-upload-pack\n":
			if err := state.checkProject(m); err != nil {
				return err
			}
			return serveReview(ctx, git, project, state, m, reader, output, diagnostics)
		case "\n":
			return nil
		default:
			return errors.New("unsupported Git review helper request")
		}
	}
}

func serveReview(ctx context.Context, git, project string, state StateLayout, m LaunchManifest, input io.Reader, output, diagnostics io.Writer) error {
	// RunReviewHelper holds the review lock across the manifest read, refresh,
	// publication and upload-pack.
	incoming, served, err := state.reviewRepositories(ctx, m)
	if err != nil {
		return err
	}
	defer maintainPinnedCache(ctx, git, incoming, diagnostics)
	defer maintainCache(ctx, git, served, diagnostics)
	running, err := reviewSandboxRunning(m)
	if err != nil {
		return err
	}
	if running {
		if err := state.refreshReviewIncoming(ctx, m, incoming); err != nil {
			return err
		}
	} else {
		snapshot, err := readBranchSnapshot(incoming)
		if err != nil {
			return err
		}
		switch snapshot {
		case snapshotUnfinished:
			fmt.Fprintln(diagnostics, "Warning: Sandbox stopped or Git relay inactive. The last sandbox branch update did not finish. Branches may be old or missing.")
		case snapshotComplete:
			fmt.Fprintln(diagnostics, "Sandbox stopped or Git relay inactive; checking its last branch snapshot, which may be older than its latest work.")
		case "":
			return errors.New("no sandbox branch snapshot is available for stopped review fetch")
		}
	}
	mirrors, release, err := state.pinMirrorObjects(ctx, m)
	if err != nil {
		return err
	}
	defer release()
	destination, objects, err := trustedReviewHistory(ctx, git, project, string(m.Review), mirrors)
	if err != nil {
		return err
	}
	refused, err := state.publishReviewSnapshot(ctx, m, incoming, served, destination, objects)
	if err != nil {
		return err
	}
	release()
	for _, branch := range refused {
		fmt.Fprintf(diagnostics, "jailbox: not serving branch %s: %s\n",
			strconv.QuoteToASCII(strings.TrimPrefix(branch.Ref, "refs/heads/")), allProtectionReasons(branch.Comparisons))
		if len(branch.Comparisons.withOutcome(historyRefused)) == 0 {
			fmt.Fprintf(diagnostics, "jailbox: run jailbox review %s on the host to review changes that need approval.\n",
				reviewprotocol.ShellQuote(strings.TrimPrefix(branch.Ref, "refs/heads/")))
		}
	}
	// An empty line acknowledges the connect request. From this point the
	// stream is native Git traffic, with no intermediary line processing.
	if _, err := io.WriteString(output, "\n"); err != nil {
		return err
	}
	cmd := gitCommand(ctx, git, served, "", "--no-replace-objects", "upload-pack", served)
	if os.Getenv("GIT_PROTOCOL") == "version=2" {
		cmd.Env = append(cmd.Env, "GIT_PROTOCOL=version=2")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, output, diagnostics
	if err := cmd.Run(); err != nil {
		return errors.New("could not serve checked Git review history")
	}
	return nil
}

var errReviewLaunchMismatch = errors.New("the sandbox's SSH credentials do not match the recorded launch. Let any launch in progress finish and retry. If the mismatch persists, run 'jailbox stop' (keeps persistent homes and deletes ephemeral homes), then repeat the original launch with the same --config selection or matching machine environment.")

// A launch can replace the SSH keys before recording its relay state.
// Refuse host review before using Git with a different launch's credentials.
func reviewSandboxState(m LaunchManifest) (bool, error) {
	generation, err := sshGeneration(string(m.SSHConfig))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errors.New("could not inspect the sandbox's SSH generation")
	}
	if generation != m.SSHGeneration {
		return false, errReviewLaunchMismatch
	}
	_, err = os.Lstat(string(m.SSHConfig))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, errors.New("could not inspect the sandbox's SSH state")
	}
	return true, nil
}

func reviewSandboxRunning(m LaunchManifest) (bool, error) {
	running, err := reviewSandboxState(m)
	if errors.Is(err, errReviewLaunchMismatch) {
		return false, nil // ordinary Git fetch can still recheck its last snapshot
	}
	return running, err
}

// Only a repository that completed a refresh can have either marker.
// An empty replacement for a damaged repository starts without one.
const (
	branchSnapshotFile = "jailbox-branch-snapshot"
	snapshotComplete   = "complete\n"
	snapshotUnfinished = "unfinished\n"
)

func readBranchSnapshot(incoming string) (string, error) {
	data, err := privatefile.Read(filepath.Join(incoming, branchSnapshotFile), 32)
	if err != nil || data == nil {
		return "", err
	}
	switch string(data) {
	case snapshotComplete, snapshotUnfinished:
		return string(data), nil
	default:
		return "", errors.New("invalid sandbox branch snapshot marker")
	}
}

func (state StateLayout) refreshReviewIncoming(ctx context.Context, m LaunchManifest, incoming string) error {
	git := string(m.Git)
	// The review lock excludes snapshot readers. Git must prune a before
	// writing a/b (and vice versa), so interruption can leave partial refs.
	snapshot, err := readBranchSnapshot(incoming)
	if err != nil {
		// A damaged marker cannot prove that a refresh ever completed.
		// Remove it before Git runs so a failed retry leaves no marker.
		if removeErr := os.Remove(filepath.Join(incoming, branchSnapshotFile)); removeErr != nil {
			return errors.Join(err, removeErr)
		}
	} else if snapshot == snapshotComplete {
		if err := privatefile.Write(incoming, branchSnapshotFile, []byte(snapshotUnfinished), 0600); err != nil {
			return err
		}
	}
	err = refreshIncoming(ctx, git, incoming, m)
	if err != nil && !errors.As(err, new(incompleteHistory)) {
		broken, inspectErr := brokenHistory(ctx, git, incoming)
		if inspectErr != nil {
			return inspectErr
		}
		if broken {
			err = state.ReplaceDamagedCache(ctx, git, m.checkout(), IncomingCache, "")
			if err == nil {
				err = refreshIncoming(ctx, git, incoming, m)
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil {
		return privatefile.Write(incoming, branchSnapshotFile, []byte(snapshotComplete), 0600)
	}
	return writeFailure("could not refresh the sandbox's branches; no new review state was published", err)
}

func sandboxReviewURL(m LaunchManifest) (string, error) {
	if m.Container == "" || strings.ContainsAny(m.Container, " %\x00") {
		return "", errors.New("invalid sandbox SSH host name")
	}
	return "ext::ssh -F " + extArgument(string(m.SSHConfig)) + " -T -o BatchMode=yes -o ConnectTimeout=5 " +
		m.Container + " " + forwardproto.ContainerHelper + " " + buildversion.Version + " review-upload", nil
}

// refreshIncoming copies the sandbox clone's branches over jailbox SSH into
// private incoming storage. Git upload-pack runs in the sandbox; host Git
// never reads the clone or its configuration.
func refreshIncoming(ctx context.Context, git, incoming string, m LaunchManifest) error {
	url, err := sandboxReviewURL(m)
	if err != nil {
		return err
	}
	fetch := gitCommand(ctx, git, incoming, "ext", "-c", "protocol.ext.allow=always", "--git-dir="+incoming,
		"fetch", "--quiet", "--prune", "--no-tags", "--no-auto-gc", "--no-write-fetch-head", "--no-recurse-submodules",
		url, "+refs/heads/*:refs/heads/*")
	return fetch.fetchHistory("the sandbox", nil)
}

// Only inspection Git processes borrow these objects. The incoming store
// can then be used to negotiate without exposing the host's private history.
func trustedReviewHistory(ctx context.Context, git, project, review string, mirrors []mirrorObjects) ([]string, []string, error) {
	reviewPrefixes, err := reviewTrackingPrefixes(ctx, git, project, review)
	if err != nil {
		return nil, nil, err
	}
	output, err := inspectionOutput(localInspection(ctx, git, project, "--git-dir=.git", "for-each-ref",
		"--format=%(objectname) %(refname)", "refs/heads/", "refs/tags/", "refs/remotes/"))
	if err != nil {
		return nil, nil, errors.New("could not list host repository history")
	}
	// Snapshot only IDs. Let Git inspect commit types and peel annotated
	// tags in isolation, without installing any host-controlled ref names.
	var refs strings.Builder
	snapshot := make(map[string]bool)
	for line := range strings.Lines(string(output)) {
		id, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if !ok || !validObjectID(id) || name == "" {
			return nil, nil, errors.New("invalid host repository history")
		}
		if slices.ContainsFunc(reviewPrefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
			continue
		}
		if !snapshot[id] {
			fmt.Fprintf(&refs, "create refs/tags/%s %s\n", id, id)
			snapshot[id] = true
		}
	}
	store, err := openInspectionStore(ctx, git, project)
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(store.dir)
	update := store.command(ctx, git, "update-ref", "--stdin")
	update.Stdin = strings.NewReader(refs.String())
	if _, err := inspectionOutput(update); err != nil {
		return nil, nil, errors.New("could not resolve host repository references locally")
	}
	output, err = inspectionOutput(store.command(ctx, git, "for-each-ref", "--format=%(objectname) %(objecttype) %(*objectname) %(*objecttype)"))
	if err != nil {
		return nil, nil, errors.New("could not inspect host repository history")
	}
	var tips []string
	seen := make(map[string]bool)
	add := func(id string) {
		if !seen[id] {
			tips = append(tips, id)
			seen[id] = true
		}
	}
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, " ")
		if len(fields) != 4 || !snapshot[fields[0]] {
			return nil, nil, errors.New("invalid host repository history")
		}
		delete(snapshot, fields[0])
		id := ""
		if fields[1] == "commit" {
			id = fields[0]
		} else if fields[3] == "commit" {
			id = fields[2]
		}
		if id != "" {
			if !validObjectID(id) {
				return nil, nil, errors.New("invalid host repository history")
			}
			add(id)
		}
	}
	if len(snapshot) != 0 {
		return nil, nil, errors.New("incomplete host repository history")
	}
	objects := []string{store.objects}
	for _, mirror := range mirrors {
		objects = append(objects, mirror.objectDirectory())
		for _, tip := range mirror.View.Tips {
			add(tip)
		}
	}
	return tips, objects, nil
}

func reviewTrackingPrefixes(ctx context.Context, git, project, review string) ([]string, error) {
	var prefixes []string
	if review != "" {
		prefixes = append(prefixes, "refs/remotes/"+review+"/")
	}
	output, err := inspectionOutput(localInspection(ctx, git, project, "--git-dir=.git", "config", "--null", "--includes", "--get-regexp", `^remote\..*\.url$`))
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && len(output) == 0 {
			return prefixes, nil
		}
		return nil, errors.New("could not identify host review tracking refs")
	}
	for _, record := range strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00") {
		key, address, ok := strings.Cut(record, "\n")
		if !ok {
			return nil, errors.New("invalid host Git remote configuration")
		}
		if strings.HasPrefix(address, "jailbox::") {
			remote := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
			prefixes = append(prefixes, "refs/remotes/"+remote+"/")
		}
	}
	return prefixes, nil
}

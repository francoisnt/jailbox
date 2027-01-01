package gitrelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/service"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

// hostRemote is a remote of the host repository with its addresses as
// written in the host configuration.
type hostRemote struct {
	name     string
	urls     []string
	pushURLs []string
}

// hostRemotes lists the remotes the relay serves. Remotes with jailbox
// review addresses, without an address, or with names Git could read as an
// option are left out. Reading configuration runs no programs.
func hostRemotes(ctx context.Context, git, root string, diagnostics io.Writer) ([]hostRemote, error) {
	names, err := hostRemoteNames(ctx, git, root)
	if err != nil {
		return nil, err
	}
	var result []hostRemote
	for _, name := range names {
		urls, err := configValues(ctx, git, root, "remote."+name+".url")
		if err != nil {
			return nil, err
		}
		pushURLs, err := configValues(ctx, git, root, "remote."+name+".pushurl")
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(urls, func(url string) bool { return strings.HasPrefix(url, "jailbox::") }) {
			continue
		}
		if strings.HasPrefix(name, "-") || len(urls) == 0 {
			fmt.Fprintf(diagnostics, "Notice: the Git relay does not serve host remote %s.\n", strconv.Quote(name))
			continue
		}
		result = append(result, hostRemote{name: name, urls: urls, pushURLs: pushURLs})
	}
	return result, nil
}

// hostRemoteNames also checks the reserved name during read-only preflight.
// Preparation checks again in case host Git configuration changed meanwhile.
func hostRemoteNames(ctx context.Context, git, root string) ([]string, error) {
	names, err := registrationGit(ctx, git, root, "remote").Output()
	if err != nil {
		return nil, errors.New("could not list host Git remotes")
	}
	if len(names) == 0 {
		return nil, nil
	}
	result := strings.Split(strings.TrimSuffix(string(names), "\n"), "\n")
	if slices.Contains(result, forwardproto.CheckRemote) {
		return nil, fmt.Errorf("a host Git remote already uses %s; rename it and retry", forwardproto.CheckRemote)
	}
	return result, nil
}

func configValues(ctx context.Context, git, root, key string) ([]string, error) {
	values, err := remoteValues(ctx, git, root, key, false)
	if err != nil {
		return nil, err
	}
	if values == "" {
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(values, "\x00"), "\x00"), nil
}

func remoteNames(remotes []hostRemote) []string {
	var names []string
	for _, remote := range remotes {
		names = append(names, remote.name)
	}
	return names
}

// absoluteLocalURL resolves a relative local path against the host checkout,
// as Git resolves it from there. Other address forms are kept as written.
func absoluteLocalURL(root, url string) string {
	if classifyURL(url) != transportLocal || filepath.IsAbs(url) || strings.Contains(url, "://") {
		return url
	}
	return filepath.Join(root, url)
}

// PrepareSandboxClone creates the clone on first launch and leaves an
// existing clone untouched.
func PrepareSandboxClone(ctx context.Context, relayDir, git, project string, diagnostics io.Writer) error {
	var filled FilledCopies
	return filled.Prepare(ctx, relayDir, git, project, diagnostics)
}

func (filled *FilledCopies) Prepare(ctx context.Context, relayDir, git, project string, diagnostics io.Writer) (result error) {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return err
	}
	if info, err := os.Lstat(state.ClonePath()); err == nil {
		if !info.IsDir() {
			return errors.New("sandbox clone must be a real directory")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("could not inspect sandbox clone state: %w", err)
	}
	state, unlock, err := lockRegistration(ctx, relayDir, diagnostics)
	if err != nil {
		return err
	}
	defer unlock()
	if err := state.removeAbandonedCopies(diagnostics); err != nil {
		return err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, filled.remove())
		}
	}()
	checkout, err := DetectCheckout(ctx, git, project)
	if err != nil {
		return err
	}
	remotes, err := hostRemotes(ctx, git, checkout.Root, io.Discard)
	if err != nil {
		return err
	}
	dirty, err := hostWorkLeftBehind(ctx, git, relayDir, *checkout)
	if err != nil {
		return errors.New("could not check host work left out of the sandbox clone")
	}
	err = createClone(ctx, git, *checkout, state.ClonePath(), remoteNames(remotes), diagnostics, filled)
	if err != nil {
		return err
	}

	fmt.Fprintf(diagnostics, "Created the sandbox Git clone from branch %s.\n", strconv.Quote(checkout.Branch))
	if dirty {
		fmt.Fprintln(diagnostics, "Warning: Only committed work is copied. Uncommitted edits stay on the host, including staged changes and untracked files such as ignored local settings.")
	}
	return nil
}

// Even a raw worktree diff can run clean filters when an index entry
// and a file have matching timestamps. Compare the host index and files
// under empty Git configuration. The other two queries never read file
// contents and keep the host's normal ignore rules.
func hostWorkLeftBehind(ctx context.Context, git, relayDir string, checkout Checkout) (bool, error) {
	for _, args := range [][]string{
		{"diff-index", "--cached", "--raw", "--no-ext-diff", "--no-renames", checkout.Commit, "--"},
		{"ls-files", "--others", "--exclude-standard", "-z"},
	} {
		changes, err := worktreeInspection(ctx, git, checkout.Root, args...)
		if err != nil || len(changes) > 0 {
			return len(changes) > 0, err
		}
	}
	index, err := worktreeInspection(ctx, git, checkout.Root, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return false, err
	}
	scratch, err := os.MkdirTemp(relayDir, ".worktree-")
	if err != nil {
		return false, err
	}
	defer os.RemoveAll(scratch)
	if err := gitCommand(ctx, git, scratch, "", "init", "--bare", "--template=", "--object-format="+gitObjectFormat(len(checkout.Commit))).runWrite(); err != nil {
		return false, err
	}
	cmd := gitCommand(ctx, git, checkout.Root, "", "--git-dir="+scratch, "--work-tree="+checkout.Root, "diff-files", "--raw", "--no-ext-diff", "--ignore-submodules=all")
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_INDEX_FILE="+strings.TrimSuffix(string(index), "\n"))
	changes, err := cmd.Output()
	return len(changes) > 0, err
}

// LaunchSettings are the host decisions for one launch.
type LaunchSettings struct {
	ExpectedScope string
	Mode          Mode
	ProjectConfig bool
	Allow         PushAllow
	ProjectID     string
	Container     string
	SSHConfig     string
	ServerDir     string // the read-only sandbox SSH runtime directory
	Core          string // the jailcore program the push hook runs
	Policy        pathpolicy.PathPolicy
}

// PrepareLaunch makes the relay state match the host repository for a new
// sandbox: mirrors for current host remotes, review storage, the push hook,
// the host review remote, the launch manifest, and the sandbox's remote
// definitions. It never runs Git in the sandbox clone. No relay operation
// can run from the sandbox during launch. Host review fetches may still
// run against the stopped sandbox, so they share the review lock.
func PrepareLaunch(ctx context.Context, relayDir, git, project string, settings LaunchSettings, diagnostics io.Writer) (string, Registration, error) {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return "", Registration{}, err
	}
	checkout, err := DetectCheckout(ctx, git, project)
	if err != nil {
		return "", Registration{}, err
	}
	transfers, err := state.quiesce(ctx, diagnostics)
	if err != nil {
		return "", Registration{}, err
	}
	defer transfers.Close()
	if settings.Mode != ModeDirect && settings.Mode != ModeHold {
		return "", Registration{}, errors.New("invalid Git relay launch mode")
	}
	remotes, err := hostRemotes(ctx, git, checkout.Root, diagnostics)
	if err != nil {
		return "", Registration{}, err
	}
	addresses := make([]remoteDefinition, len(remotes))
	for i, r := range remotes {
		addresses[i].Name = []byte(r.name)
	}
	var scope string
	if settings.ProjectConfig || settings.Mode == ModeDirect {
		inputs, err := hostinputs.InspectGit(ctx, git, checkout.Root, settings.ProjectConfig, settings.Mode == ModeDirect)
		if err != nil {
			return "", Registration{}, err
		}
		scope = hostinputs.GitDigest(inputs)
		if settings.ExpectedScope != "" && scope != settings.ExpectedScope || len(inputs) != len(remotes) {
			return "", Registration{}, errScope
		}
		for i, r := range inputs {
			if remotes[i].name != r.Name || !slices.Equal(remotes[i].urls, r.URLs) || !slices.Equal(remotes[i].pushURLs, r.PushURLs) {
				return "", Registration{}, errScope
			}
			addresses[i].Settings = r.Settings
			addresses[i].Destination = hostinputs.Digest(r.Destination)
		}
	}
	lock, err := state.CacheLock(ctx, ServedCache, "", reviewLockNotice(diagnostics))
	if err != nil {
		return "", Registration{}, err
	}
	defer lock.Close()
	if err := state.removeAbandonedCopies(diagnostics); err != nil {
		return "", Registration{}, err
	}
	ssh, err := filepath.Abs(settings.SSHConfig)
	if err != nil {
		return "", Registration{}, err
	}
	generation, err := sshGeneration(ssh)
	if err != nil {
		return "", Registration{}, errors.New("could not identify the launch's SSH generation")
	}
	manifest := LaunchManifest{
		SSHConfig: []byte(ssh), SSHGeneration: generation,
		launchSession: launchSession{Generation: generation, Addresses: addresses, Scope: scope},
		Mode:          settings.Mode, Allow: settings.Allow, ProjectConfig: settings.ProjectConfig,
		Project: []byte(checkout.Root), Commit: checkout.Commit, Git: []byte(git),
		RootWritable: settings.Policy.RootWritable, ReadOnly: toBytes(settings.Policy.ReadOnly),
		Writable: toBytes(settings.Policy.Writable), ReviewPaths: toBytes(settings.Policy.Review), Anchors: toBytes(settings.Policy.Anchors),
		Remotes:   toBytes(remoteNames(remotes)),
		Container: settings.Container,
	}
	if err := manifest.prepareSession(ctx, remotes); err != nil {
		return "", Registration{}, err
	}
	if err := state.prepareMirrors(ctx, manifest, remotes, diagnostics); err != nil {
		return "", Registration{}, err
	}
	for _, kind := range []CacheKind{IncomingCache, ServedCache} {
		if err := state.ensureCache(ctx, git, *checkout, kind, ""); err != nil {
			return "", Registration{}, err
		}
	}
	incoming, _ := state.CachePath(IncomingCache, "")
	if err := os.Remove(filepath.Join(incoming, initialFill)); err != nil && !os.IsNotExist(err) {
		return "", Registration{}, err
	}
	if err := state.writeHooks(settings.Core); err != nil {
		return "", Registration{}, err
	}
	registration, err := state.publishReview(ctx, git, settings.ProjectID, manifest, diagnostics)
	if err != nil {
		return "", registration, err
	}
	return checkout.Commit, registration, writeSandboxRemoteNames(settings.ServerDir, remoteNames(remotes))
}

const (
	repositoryTempPrefix = ".gitrelay-"
	mirrorTempPrefix     = ".mirror-view-"
)

// The transfer and review locks exclude all cache writers. The caller
// serializes launches per project. No staging directory is live here.
func (state StateLayout) removeAbandonedCopies(diagnostics io.Writer) error {
	entries, err := os.ReadDir(state.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(state.root, entry.Name())
		if strings.HasPrefix(entry.Name(), mirrorTempPrefix) {
			seed := filepath.Join(path, "seed")
			if _, err := os.Lstat(seed); err == nil {
				fmt.Fprintf(diagnostics, "Warning: Kept a previous Git relay copy at %q. See docs/development.md#relay-cache-recovery.\n", seed)
				continue
			} else if !os.IsNotExist(err) {
				return fmt.Errorf("could not inspect the previous Git relay copy: %w", err)
			}
		} else if !strings.HasPrefix(entry.Name(), repositoryTempPrefix) {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return fmt.Errorf("could not remove an abandoned Git relay copy: %w", err)
		}
	}
	return nil
}

func (state StateLayout) prepareMirrors(ctx context.Context, m LaunchManifest, remotes []hostRemote, diagnostics io.Writer) error {
	git, checkout := string(m.Git), m.checkout()
	current := make(map[string]bool)
	for _, remote := range remotes {
		if err := state.ensureCache(ctx, git, checkout, MirrorCache, remote.name); err != nil {
			return err
		}
		path, err := state.CachePath(MirrorCache, remote.name)
		if err != nil {
			return err
		}
		current[filepath.Base(path)] = true
		if err := configureMirror(ctx, git, path, m.sessionDir()); err != nil {
			return err
		}
		up, err := newUpstream(ctx, m, state.hooksPath(), path, remote.name, os.Environ())
		if err != nil {
			return cacheInspectionError{path, err}
		}
		if _, _, err := state.bindMirror(ctx, m, up, "", ""); err != nil {
			var address addressError
			if !errors.As(err, &address) || ctx.Err() != nil {
				return err
			}
			if err := os.Remove(filepath.Join(path, mirrorViewFile)); err != nil && !os.IsNotExist(err) {
				return err
			}
			fmt.Fprintf(diagnostics, "Warning: %v. Check this remote's Git configuration before using it.\n", address)
		}
	}
	entries, err := os.ReadDir(state.root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := strings.TrimSuffix(strings.TrimSuffix(entry.Name(), ".lock"), ".view")
		if strings.HasPrefix(name, "mirror-") && !current[name] {
			if err := os.RemoveAll(filepath.Join(state.root, entry.Name())); err != nil {
				return fmt.Errorf("could not remove the relay copy of a removed host remote: %w", err)
			}
		}
	}
	return nil
}

// Write the remote definitions once, outside every persistent mirror. A
// local include preserves Git's URL rewriting and hasconfig conditions.
func (m LaunchManifest) prepareSession(ctx context.Context, remotes []hostRemote) error {
	dir := m.sessionDir()
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(m.launchSession)
	if err != nil {
		return err
	}
	if err := privatefile.Write(dir, "scope.json", data, 0600); err != nil {
		return err
	}
	config := filepath.Join(dir, "remotes")
	// All mirrors include this file. Write the fixed transfer settings once
	// instead of running three config commands per mirror and clean copy.
	const settings = "[gc]\n autoDetach = false\n[maintenance]\n autoDetach = false\n[core]\n logAllRefUpdates = false\n"
	if err := privatefile.Write(dir, "remotes", []byte(settings), 0600); err != nil {
		return err
	}
	run := func(args ...string) error {
		return gitCommand(ctx, string(m.Git), dir, "", append([]string{"config", "--file", config}, args...)...).runWrite()
	}
	for _, remote := range remotes {
		for key, values := range map[string][]string{"url": remote.urls, "pushurl": remote.pushURLs} {
			for _, value := range values {
				if err := run("--add", "remote."+remote.name+"."+key, value); err != nil {
					return writeFailure("could not update relay copy configuration", err)
				}
			}
		}
	}
	return nil
}

func configureMirror(ctx context.Context, git, mirror, session string) error {
	config := filepath.Join(mirror, "config")
	run := func(args ...string) error {
		return gitCommand(ctx, git, mirror, "", append([]string{"config", "--file", config}, args...)...).runWrite()
	}
	sections, err := optionalConfig(gitCommand(ctx, git, mirror, "", "config", "--file", config, "--null", "--name-only",
		"--get-regexp", `^remote\.`))
	if err != nil {
		return cacheInspectionError{mirror, errors.New("could not read relay copy configuration")}
	}
	removed := make(map[string]bool)
	for key := range bytes.SplitSeq(bytes.TrimSuffix(sections, []byte{0}), []byte{0}) {
		section := string(key)
		if index := strings.LastIndexByte(section, '.'); index > 0 {
			section = section[:index]
		}
		if section != "" && !removed[section] {
			removed[section] = true
			if err := run("--remove-section", section); err != nil {
				return writeFailure("could not update relay copy configuration", err)
			}
		}
	}
	if err := run("--replace-all", "include.path", filepath.Join(session, "remotes")); err != nil {
		return writeFailure("could not configure relay session", err)
	}
	return nil
}

// writeHooks installs the only hook receive-pack runs on a mirror.
func (state StateLayout) writeHooks(core string) error {
	if !filepath.IsAbs(core) || strings.ContainsAny(core, "\x00\n") {
		return errors.New("invalid jailbox core program path")
	}
	hooks := state.hooksPath()
	if err := os.RemoveAll(hooks); err != nil {
		return err
	}
	if err := os.Mkdir(hooks, 0700); err != nil {
		return err
	}
	quoted := "'" + strings.ReplaceAll(core, "'", `'\''`) + "'"
	script := fmt.Sprintf("#!/bin/sh\nexec %s %s\n", quoted, strings.Join(service.Args("git-proc-receive"), " "))
	return privatefile.Write(hooks, "proc-receive", []byte(script), 0700)
}

// RestoreReview registers the replacement checkout without changing the
// running sandbox's launch permissions or its upstream addresses.
func RestoreReview(ctx context.Context, relayDir, git, project, projectID string, diagnostics io.Writer) (Registration, error) {
	state, unlock, err := lockRegistration(ctx, relayDir, diagnostics)
	if err != nil {
		return Registration{}, err
	}
	defer unlock()
	manifest, err := state.launchSettings()
	if err != nil {
		return Registration{}, err
	}
	if string(manifest.Project) != project {
		return Registration{}, errors.New("Git relay launch belongs to another project")
	}
	// The checkout could have changed while we waited for a transfer.
	check, err := projectidentity.Inspect(filepath.Dir(relayDir), project)
	if err != nil {
		return Registration{}, err
	}
	if !check.Pending || check.Changed {
		return Registration{}, errors.New("project changed during registration. Run 'jailbox' again")
	}
	return state.publishReview(ctx, git, projectID, manifest, diagnostics)
}

func (state StateLayout) publishReview(ctx context.Context, git, projectID string, manifest LaunchManifest, diagnostics io.Writer) (Registration, error) {
	registration, err := state.registerReview(ctx, git, string(manifest.Project), projectID, diagnostics)
	if err != nil {
		return registration, err
	}
	manifest.Review = []byte(registration.Remote.Name)
	manifest.ReviewAddress, manifest.ReviewReady = registration.Remote.Address, registration.Available
	return registration, state.writeManifest(manifest)
}

// registerReview registers the host review remote, replacing an owned
// registration recorded under a different name, such as a renamed worktree.
func (state StateLayout) registerReview(ctx context.Context, git, root, projectID string, diagnostics io.Writer) (Registration, error) {
	remote, err := IdentifyReviewRemote(ctx, git, root, projectID)
	if err != nil {
		return Registration{}, err
	}
	previous, err := state.ReadReviewReceipt()
	if err != nil {
		return Registration{}, err
	}
	matching := previous != nil && string(previous.Project) == root && previous.Remote() == remote
	wrote := false
	record := func() error {
		if matching {
			return nil
		}
		err := state.writeReceipt(ReviewReceipt{Project: []byte(root), Name: []byte(remote.Name), Address: remote.Address})
		wrote = err == nil
		return err
	}
	registration, err := registerReviewRemote(ctx, git, root, remote, record)
	if err == nil && registration.Available && !registration.Created {
		err = record()
	}
	registration.wroteReceipt = wrote
	if wrote {
		registration.previous = previous
	}
	if err == nil && !registration.Available {
		fmt.Fprintf(diagnostics, "Notice: the host repository already has a remote named %s; jailbox did not register its review remote.\n", strconv.Quote(remote.Name))
	}
	return registration, err
}

// FinishRegistration retires an obsolete worktree registration only once
// launch has succeeded. Until then rollback can restore its receipt.
func (reg Registration) FinishRegistration(ctx context.Context, relayDir, git string, diagnostics io.Writer) {
	if reg.previous == nil {
		return
	}
	state, unlock, err := lockRegistration(ctx, relayDir, diagnostics)
	if err == nil {
		defer unlock()
		err = state.removeReceiptRemote(ctx, git, *reg.previous, diagnostics)
	}
	if err != nil {
		warnReviewRemoval(diagnostics, *reg.previous, err)
	}
}

func (reg Registration) Rollback(ctx context.Context, relayDir, git, root string, diagnostics io.Writer) error {
	if !reg.Changed() {
		return nil
	}
	state, unlock, err := lockRegistration(ctx, relayDir, diagnostics)
	if err != nil {
		return err
	}
	defer unlock()
	receipt, err := state.ReadReviewReceipt()
	if err != nil {
		return err
	}
	if receipt == nil || string(receipt.Project) != root || receipt.Remote() != reg.Remote {
		return errors.New("host review registration receipt changed; inspect it before retrying")
	}
	if reg.attempted {
		if err := undoRemoteAdd(ctx, git, root, reg.Remote); err != nil {
			return err
		}
	}
	if !reg.wroteReceipt {
		return nil
	}
	if reg.previous != nil {
		return state.writeReceipt(*reg.previous)
	}
	return state.forgetReviewRegistration()
}

// extArgument escapes one argument of a Git ext:: command line.
func extArgument(value string) string {
	return strings.NewReplacer("%", "%%", " ", "% ").Replace(value)
}

// Only names cross into the sandbox; the host destinations and authorization
// stay in private host state.
func writeSandboxRemoteNames(serverDir string, remotes []string) error {
	if !filepath.IsAbs(serverDir) {
		return errors.New("invalid sandbox runtime directory")
	}
	data, err := json.Marshal(toBytes(remotes))
	if err != nil {
		return err
	}
	return privatefile.Write(serverDir, forwardproto.RelayRemotesFile, data, 0644)
}

// RemoveReview removes the recorded review remote. Explicit project cleanup
// also retires the launch before deleting its relay state.
func RemoveReview(ctx context.Context, relayDir, git string, retireLaunch bool, diagnostics io.Writer) error {
	state, unlock, err := lockRegistration(ctx, relayDir, diagnostics)
	if err != nil {
		return err
	}
	defer unlock()
	receipt, err := state.ReadReviewReceipt()
	if err != nil {
		return err
	}
	if receipt != nil {
		if err := state.removeReceiptRemote(ctx, git, *receipt, diagnostics); err != nil {
			var unsafe unsafeRemoval
			if !retireLaunch || !errors.As(err, &unsafe) {
				return err
			}
			warnReviewRemoval(diagnostics, *receipt, err)
		} else if err := state.forgetReviewRegistration(); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !retireLaunch {
		return nil
	}
	// Prevent new reviews from entering before cleanup deletes relay state.
	if err := os.Remove(filepath.Join(state.root, manifestFile)); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("could not remove Git relay launch manifest: %w", err)
	}
	return nil
}

func warnReviewRemoval(w io.Writer, receipt ReviewReceipt, err error) {
	var unsafe unsafeRemoval
	if errors.As(err, &unsafe) {
		fmt.Fprintf(w, "Warning: left review remote %q in %q. Inspect the repository before removing it manually. %v\n", receipt.Name, receipt.Project, unsafe)
		return
	}
	fmt.Fprintf(w, "Warning: %v. Check the repository before retrying.\n", err)
}

func (state StateLayout) removeReceiptRemote(ctx context.Context, git string, receipt ReviewReceipt, diagnostics io.Writer) error {
	root := string(receipt.Project)
	removed, err := RemoveReviewRemote(ctx, git, root, receipt.Remote())
	if err != nil {
		return fmt.Errorf("could not remove the %s remote from %s: %w", strconv.Quote(string(receipt.Name)),
			strconv.Quote(root), err)
	}
	if !removed {
		fmt.Fprintf(diagnostics, "Notice: left remote %s in %s because jailbox no longer owns it.\n",
			strconv.Quote(string(receipt.Name)), strconv.Quote(root))
	}
	return nil
}

// bufio can return a complete line before reporting a simultaneous read
// error. Only EOF after the newline is harmless.
type confirmationReader struct {
	io.Reader
	failure error
}

func (r *confirmationReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil && err != io.EOF {
		r.failure = err
	}
	return n, err
}

// UninstallReviews lists the review remotes recorded in jailbox state and
// removes them only after the user agrees.
func UninstallReviews(ctx context.Context, stateHome, git string, input io.Reader, output io.Writer) error {
	projects := filepath.Join(stateHome, "jailbox", "projects")
	entries, err := os.ReadDir(projects)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	type recorded struct {
		state   StateLayout
		receipt ReviewReceipt
	}
	listing := bufio.NewWriter(output)
	var found []recorded
	for _, entry := range entries {
		if !projectIDPattern.MatchString(entry.Name()) {
			continue
		}
		relay := filepath.Join(projects, entry.Name(), "git-relay")
		if _, err := os.Lstat(relay); os.IsNotExist(err) {
			continue
		}
		state, err := OpenStateLayout(relay)
		var receipt *ReviewReceipt
		if err == nil {
			receipt, err = state.ReadReviewReceipt()
		}
		if err != nil {
			fmt.Fprintf(listing, "Notice: could not read Git relay state in %s.\n", strconv.Quote(relay))
			continue
		}
		if receipt != nil {
			found = append(found, recorded{state, *receipt})
		}
	}
	if len(found) == 0 {
		return listing.Flush()
	}
	fmt.Fprintln(listing, "jailbox registered these Git remotes in host repositories:")
	for _, item := range found {
		fmt.Fprintf(listing, "  %s in %s\n", strconv.Quote(string(item.receipt.Name)), strconv.Quote(string(item.receipt.Project)))
	}
	fmt.Fprint(listing, "Remove them? [y/N] ")
	if err := listing.Flush(); err != nil {
		return fmt.Errorf("could not display Git remote removal prompt: %w", err)
	}
	reader := &confirmationReader{Reader: input}
	answer, err := bufio.NewReader(reader).ReadString('\n')
	if err == nil {
		err = reader.failure
	}
	if err != nil {
		return fmt.Errorf("could not read Git remote removal confirmation: %w", err)
	}
	if answer = strings.TrimSpace(answer); answer != "y" && answer != "Y" && answer != "yes" {
		fmt.Fprintln(output, "\nLeft the remotes in place.")
		return nil
	}

	fmt.Fprintln(output)
	for _, item := range found {
		err := func() error {
			lock, err := item.state.CacheLock(ctx, ServedCache, "", reviewLockNotice(output))
			if err != nil {
				return err
			}
			defer lock.Close()
			current, err := item.state.ReadReviewReceipt()
			if err != nil || current == nil {
				return err
			}
			if current.Remote() != item.receipt.Remote() || !bytes.Equal(current.Project, item.receipt.Project) {
				return errors.New("a Git review registration changed after confirmation; left it in place")
			}
			if err := item.state.removeReceiptRemote(ctx, git, *current, output); err != nil {
				warnReviewRemoval(output, *current, err)
				return nil
			}
			return item.state.forgetReviewRegistration()
		}()
		if err != nil {
			fmt.Fprintf(output, "Warning: could not finish review cleanup for %q in %q: %v\n", item.receipt.Name, item.receipt.Project, err)
		}
	}
	return nil
}

func lockRegistration(ctx context.Context, relayDir string, diagnostics io.Writer) (StateLayout, func(), error) {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return state, nil, err
	}
	transfers, err := state.quiesce(ctx, diagnostics)
	if err != nil {
		return state, nil, err
	}

	lock, err := state.CacheLock(ctx, ServedCache, "", reviewLockNotice(diagnostics))
	if err != nil {
		transfers.Close()
		return state, nil, err
	}
	return state, func() {
		lock.Close()
		transfers.Close()
	}, nil
}

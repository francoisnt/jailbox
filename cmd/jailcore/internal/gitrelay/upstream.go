package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/gitendpoint"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// Upstream operations run host Git on a mirror in the developer's launch
// environment. These variables select the developer's own SSH programs,
// prompts and configuration files; every other GIT_ variable is dropped.
var userGitEnvironment = []string{
	"GIT_SSH", "GIT_SSH_COMMAND", "GIT_SSH_VARIANT", "GIT_ASKPASS", "GIT_PROXY_COMMAND",
	"GIT_SSL_CAINFO", "GIT_SSL_CAPATH", "GIT_SSL_CERT", "GIT_SSL_KEY", "GIT_SSL_NO_VERIFY",
	"GIT_SSL_CERT_PASSWORD_PROTECTED", "GIT_HTTP_USER_AGENT",
}
var userGitConfigSources = []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM"}

// upstreamEnvironment keeps the non-Git launch environment and the selected
// Git variables.
func upstreamEnvironment(environ []string, configSources bool) []string {
	var result []string
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "GIT_") || slices.Contains(userGitEnvironment, name) ||
			configSources && slices.Contains(userGitConfigSources, name) {
			result = append(result, entry)
		}
	}
	return result
}

var errScope = errors.New("Git permissions changed since launch. Run jailbox stop and launch again after checking the host settings")

func (m LaunchManifest) remoteScope(name string) remoteDefinition {
	for _, r := range m.Addresses {
		if string(r.Name) == name {
			return r
		}
	}
	return remoteDefinition{}
}

type upstream struct {
	session string
	mirror  string
	git     string
	dir     string
	project string
	remote  string
	env     []string
}

// The relay owns these settings even where user configuration sets them:
// hooks, extra pushed refs and submodule recursion are not part of a relayed
// transfer, and maintenance must stay under the operation's lock.
func relayOverrides(hooks string) [][2]string {
	return [][2]string{
		{"push.followTags", "false"}, {"push.gpgSign", "false"}, {"push.recurseSubmodules", "no"},
		{"push.pushOption", ""}, {"fetch.recurseSubmodules", "false"}, {"submodule.recurse", "false"},
		{"gc.autoDetach", "false"}, {"maintenance.autoDetach", "false"}, {"core.hooksPath", hooks},
	}
}

func newUpstream(ctx context.Context, m LaunchManifest, hooks, mirror, remote string, environ []string) (*upstream, error) {
	u := &upstream{session: m.sessionDir(), mirror: mirror, git: string(m.Git), dir: mirror, project: string(m.Project), remote: remote}
	env := upstreamEnvironment(environ, !m.ProjectConfig)
	env = append(env, "GIT_DIR="+mirror, "GIT_TERMINAL_PROMPT=0")
	var config [][2]string
	if m.ProjectConfig {
		// Relative paths and credential helpers resolve from the host checkout,
		// while the transfer still targets only the mirror.
		u.dir = string(m.Project)
		replay, err := projectSettings(ctx, u.git, u.dir, remote, environ)
		if err != nil {
			return nil, err
		}
		config = replay
		env = append(env, "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	} else {
		// Preserve connection and authentication settings supplied by the
		// launch environment without applying global/system settings twice.
		replay, err := commandSettings(ctx, u.git, mirror, remote, environ)
		if err != nil {
			return nil, err
		}
		config = replay
		// Any URL form outside these transports runs a program the URL selects.
		env = append(env, "GIT_ALLOW_PROTOCOL=file:git:http:https:ssh")
	}
	changed := m.ProjectConfig && hostinputs.SettingsDigest(config) != m.remoteScope(remote).Settings
	config = append(config, relayOverrides(hooks)...)
	env = append(env, "GIT_CONFIG_COUNT="+strconv.Itoa(len(config)))
	for i, entry := range config {
		key := fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, entry[0])
		value := fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, entry[1])
		if err := validateReplayEntry(entry[0], key, value); err != nil {
			return nil, err
		}
		env = append(env, key, value)
	}
	if changed {
		return nil, errScope
	}
	u.env = env
	return u, nil
}

// Git's config reader can return a value larger than exec can pass as a
// single environment string. Refuse it explicitly, without printing its
// value or URL-scoped subsection (which can contain credentials).
func validateReplayEntry(setting, key, value string) error {
	limit := 256 * 1024 // Darwin's total argument/environment ceiling
	if runtime.GOOS == "linux" {
		limit = 32 * os.Getpagesize() // MAX_ARG_STRLEN, including the terminating NUL
	}
	if len(key) < limit && len(value) < limit {
		return nil
	}
	return fmt.Errorf("cannot reproduce Git connection setting %s: it exceeds the executable environment limit", settingDisplayName(setting))
}

func settingDisplayName(setting string) string {
	section, rest, _ := strings.Cut(setting, ".")
	if index := strings.LastIndexByte(rest, '.'); index >= 0 {
		return section + ".<scope>." + rest[index+1:]
	}
	return setting
}

// A collection of individually valid replay entries can also exceed the
// kernel's aggregate argument/environment budget. This is an explicit
// replay failure, not an unreachable remote. Never include setting values.
func (u *upstream) replayLimitError() error {
	var names []string
	for _, entry := range u.env {
		key, setting, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, "GIT_CONFIG_KEY_") || !hostinputs.ConnectionSetting(setting, u.remote) {
			continue
		}
		name := settingDisplayName(setting)
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
		if len(names) == 3 {
			break
		}
	}
	if len(names) == 0 {
		return errors.New("Git launch environment exceeds the executable environment limit")
	}
	return fmt.Errorf("cannot reproduce Git connection settings (including %s): combined executable environment exceeds its limit", strings.Join(names, ", "))
}

func (u *upstream) command(ctx context.Context, args ...string) *relayCommand {
	cmd := newRelayCommand(ctx, u.git, args...)
	cmd.Dir, cmd.Env = u.dir, u.env
	cmd.destination = u.mirror
	return cmd
}

// projectSettings lists the host repository's connection and authentication
// settings, in host order with repeated and empty values. Reading
// configuration runs no programs.
func projectSettings(ctx context.Context, git, project, remote string, environ []string) ([][2]string, error) {
	// Git config silently falls back to non-project settings when the
	// checkout disappears. Require the launch root, including for worktrees.
	if _, err := os.Stat(project + "/.git"); err != nil {
		return nil, fmt.Errorf("could not inspect host checkout for %s", remote)
	}
	cmd := newRelayCommand(ctx, git, "--git-dir=.git", "config", "--includes", "--list", "-z")
	cmd.Dir, cmd.Env = project, append(upstreamEnvironment(environ, true), configEnvironment(environ)...)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
	output, err := inspectionOutput(cmd)
	if err != nil {
		return nil, fmt.Errorf("could not read the host repository's Git settings for %s", remote)
	}
	return decodeConnectionSettings(output, remote, false)
}

// configEnvironment is used only for reading Git's effective configuration;
// command-level settings are subsequently filtered and replayed once.
func configEnvironment(environ []string) []string {
	var result []string
	for _, entry := range environ {
		for _, prefix := range []string{"GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_", "GIT_CONFIG_PARAMETERS="} {
			if strings.HasPrefix(entry, prefix) {
				result = append(result, entry)
				break
			}
		}
	}
	return result
}

func commandSettings(ctx context.Context, git, mirror, remote string, environ []string) ([][2]string, error) {
	injected := configEnvironment(environ)
	if len(injected) == 0 {
		return nil, nil
	}
	cmd := newRelayCommand(ctx, git, "config", "--includes", "--null", "--show-scope", "--list")
	cmd.Dir = mirror
	cmd.Env = append(upstreamEnvironment(environ, true), injected...)
	cmd.Env = append(cmd.Env, "GIT_DIR="+mirror)
	output, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("could not read Git launch settings for host remote %s", remote)
	}
	return decodeConnectionSettings(output, remote, true)
}

func decodeConnectionSettings(output []byte, remote string, commandOnly bool) ([][2]string, error) {
	if len(output) == 0 {
		return nil, nil
	}
	fields := bytes.Split(bytes.TrimSuffix(output, []byte{0}), []byte{0})
	if commandOnly && len(fields)%2 != 0 {
		return nil, errors.New("invalid Git configuration scope records")
	}
	var result [][2]string
	for i := 0; i < len(fields); i++ {
		if commandOnly {
			scope := string(fields[i])
			i++
			if scope != "command" {
				continue
			}
		}
		key, value, hasValue := strings.Cut(string(fields[i]), "\n")
		if key == "" || !hostinputs.ConnectionSetting(key, remote) {
			continue
		}
		if !hasValue {
			value = "true"
		}
		result = append(result, [2]string{key, value})
	}
	return result, nil
}

type transportClass int

const (
	transportNative transportClass = iota // HTTP(S), SSH or git://
	transportLocal
	transportCustom // a program selected by the URL
)

var helperURL = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*::`)
var schemeURL = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*)://`)

// classifyURL follows Git's URL forms: <helper>::<address>, scheme://...,
// scp-like [user@]host:path, and local paths.
func classifyURL(url string) transportClass {
	if helperURL.MatchString(url) {
		return transportCustom
	}
	if match := schemeURL.FindStringSubmatch(url); match != nil {
		switch strings.ToLower(match[1]) {
		case "http", "https", "ssh", "git", "git+ssh", "ssh+git":
			return transportNative
		case "file":
			return transportLocal
		}
		return transportCustom
	}
	colon, slash := strings.IndexByte(url, ':'), strings.IndexByte(url, '/')
	if colon > 0 && (slash < 0 || colon < slash) {
		return transportNative
	}
	return transportLocal
}

func (u *upstream) effectiveURLs(ctx context.Context, push bool) (string, error) {
	args := []string{"remote", "get-url", "--all"}
	if push {
		args = append(args, "--push")
	}
	output, err := u.command(ctx, append(args, u.remote)...).Output()
	if err != nil {
		if errors.Is(err, syscall.E2BIG) {
			return "", u.replayLimitError()
		}
		return "", fmt.Errorf("could not read the address of host remote %s", u.remote)
	}
	urls := strings.TrimSuffix(string(output), "\n")
	if urls == "" {
		return "", fmt.Errorf("could not read the address of host remote %s", u.remote)
	}
	return urls, nil
}

// effectiveURL returns the single address Git uses after user-level
// rewriting. Several addresses for one direction are outside the relay's
// one-repository model.
func (u *upstream) effectiveURL(ctx context.Context, push bool) (string, error) {
	urls, err := u.effectiveURLs(ctx, push)
	if err != nil {
		return "", err
	}
	if strings.Contains(urls, "\n") {
		return "", fmt.Errorf("host remote %s has several addresses; the relay supports one fetch and one push address", u.remote)
	}
	return urls, nil
}

// remoteSetting uses the same effective configuration as the transfer.
func (u *upstream) remoteSetting(ctx context.Context, key string) ([]string, error) {
	output, err := u.command(ctx, "config", "--null", "--get-all", "remote."+u.remote+"."+key).Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && ctx.Err() == nil {
			return nil, nil
		}
		return nil, fmt.Errorf("could not read the transport settings for host remote %s", u.remote)
	}
	return strings.Split(strings.TrimSuffix(string(output), "\x00"), "\x00"), nil
}

// addresses records both effective addresses and checks transport selection.
// A configured helper overrides URL-based selection; its status source is
// not established merely because the URL resembles a network address.
func (u *upstream) addresses(ctx context.Context, m LaunchManifest, push bool) (fetchURL, pushURL, network string, err error) {
	fetchURL, err = u.effectiveURL(ctx, false)
	if err != nil {
		return
	}
	if push {
		pushURL, err = u.effectiveURL(ctx, true)
		if err == nil && hostinputs.Digest(pushURL) != m.remoteScope(u.remote).Destination {
			err = errScope
		}
		if err != nil {
			return
		}
	}
	helper, settingErr := u.remoteSetting(ctx, "vcs")
	if settingErr != nil {
		err = settingErr
		return
	}
	if !m.ProjectConfig && (len(helper) != 0 || classifyURL(fetchURL) == transportCustom ||
		(push && classifyURL(pushURL) == transportCustom)) {
		err = fmt.Errorf("host remote %s uses an address or transport that runs a program; set GIT_RELAY_PROJECT_CONFIG=true to allow it", u.remote)
		return
	}
	if push && len(helper) == 0 {
		network, err = u.nativePushProtocol(ctx, pushURL)
	}
	return
}

// nativePushProtocol identifies a native transport and checks that narrowing
// Git's protocol allowlist will not grant a protocol the host disallowed.
// Publication with this allowlist proves the status is from that transport;
// a custom helper or differently interpreted URL cannot silently select another.
func (u *upstream) nativePushProtocol(ctx context.Context, address string) (string, error) {
	if classifyURL(address) != transportNative {
		return "", nil
	}
	protocol := "ssh" // scp-like URL
	if match := schemeURL.FindStringSubmatch(address); match != nil {
		protocol = match[1]
		switch protocol {
		case "git+ssh", "ssh+git":
			protocol = "ssh"
		case "http", "https", "ssh", "git":
		default:
			return "", nil
		}
	}
	for _, entry := range u.env {
		if value, ok := strings.CutPrefix(entry, "GIT_ALLOW_PROTOCOL="); ok {
			if slices.Contains(strings.Split(value, ":"), protocol) {
				return protocol, nil
			}
			return "", nil
		}
	}
	for _, key := range []string{"protocol." + protocol + ".allow", "protocol.allow"} {
		output, err := u.command(ctx, "config", "--get", key).Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 1 && ctx.Err() == nil {
				continue
			}
			return "", fmt.Errorf("could not read the protocol settings for host remote %s", u.remote)
		}
		switch strings.TrimSuffix(string(output), "\n") {
		case "always", "user":
			return protocol, nil // no inherited GIT_PROTOCOL_FROM_USER
		default:
			return "", nil
		}
	}
	// Git's built-in network protocols are allowed by default.
	return protocol, nil
}

// upstreamUnavailable distinguishes a failed transport from failures to
// establish its settings or to publish the local mirror view.
type upstreamUnavailable struct{ error }
type upstreamFetchFailed struct{ error }

const noDefaultBranch = "refs/jailbox/no-default-branch"

// refresh updates branches and tags. Only fetches need the server's HEAD.
// Pruning can orphan the last completed tips before a fetch fails. Keep
// automatic cleanup disabled until refreshMirror publishes a new view.
// Git output may contain the remote's address or credentials and is never
// forwarded.
func (u *upstream) refresh(ctx context.Context, mirror, fetchURL string, includeHead bool) error {
	pinned, name, config, err := u.exactTarget(ctx, fetchURL)
	if err != nil {
		return err
	}
	fetchArgs := append(config, "-c", "fetch.unpackLimit=1", "fetch", "--quiet", "--prune", "--no-tags", "--no-auto-gc", "--no-write-fetch-head", "--refmap=",
		name, "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	fetch := pinned.command(ctx, fetchArgs...)
	if err := fetch.fetchHistory("host remote "+strconv.QuoteToASCII(u.remote), nil); err != nil {
		if errors.As(err, new(incompleteHistory)) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, syscall.E2BIG) {
			return u.replayLimitError()
		}
		return upstreamFetchFailed{writeFailure("could not fetch from host remote "+u.remote, err)}
	}
	if !includeHead {
		return nil
	}
	head, _, err := pinned.listRemote(ctx, name, true, config)
	if err != nil {
		return err
	}
	if head == "" {
		head = noDefaultBranch
	}
	if _, err := writeLocalGit(ctx, u.git, mirror, "", "symbolic-ref", "HEAD", head); err != nil {
		return fmt.Errorf("could not record the default branch of host remote %s: %w", u.remote, err)
	}
	return nil
}

// listRemote reads a remote's default branch, and optionally its branches
// and tags, without changing any repository.
func (u *upstream) listRemote(ctx context.Context, address string, headOnly bool, config []string) (string, map[string]string, error) {
	args := append(config, "ls-remote", "--symref", "--", address)
	if headOnly {
		args = append(args, "HEAD")
	}
	output, err := u.command(ctx, args...).Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		return "", nil, upstreamUnavailable{fmt.Errorf("could not list host remote %s", u.remote)}
	}
	head, refs := "", make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if target, ok := strings.CutPrefix(line, "ref: "); ok {
			if target, name, ok := strings.Cut(target, "\t"); ok && name == "HEAD" && strings.HasPrefix(target, "refs/heads/") {
				head = target
			}
			continue
		}
		id, ref, ok := strings.Cut(line, "\t")
		if ok && validObjectID(id) && (strings.HasPrefix(ref, "refs/heads/") || strings.HasPrefix(ref, "refs/tags/")) &&
			!strings.HasSuffix(ref, "^{}") {
			refs[ref] = id
		}
	}
	return head, refs, nil
}

// exactTarget keeps the original remote URLs available for conditional
// configuration and carries the original remote's transport settings over.
func (u *upstream) exactTarget(ctx context.Context, address string) (*upstream, string, []string, error) {
	address = absoluteLocalURL(u.project, address)
	alias, env, err := gitendpoint.Pin(u.env, address)
	if err != nil {
		return nil, "", nil, err
	}
	// Config keys are lowercase outside the subsection. Query the transport
	// settings together so resolving an endpoint adds only one local lookup.
	prefix := "remote." + u.remote + "."
	pattern := "^" + regexp.QuoteMeta(prefix) + `(proxy|proxyauthmethod|vcs|uploadpack|receivepack|serveroption)$`
	output, err := u.command(ctx, "config", "--null", "--get-regexp", pattern).Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || ctx.Err() != nil || len(output) != 0 {
			return nil, "", nil, fmt.Errorf("could not read the transport settings for host remote %s", u.remote)
		}
	}
	var config []string
	for record := range bytes.SplitSeq(bytes.TrimSuffix(output, []byte{0}), []byte{0}) {
		if len(record) != 0 {
			key, value, _ := strings.Cut(string(record), "\n")
			config = append(config, "-c", "remote."+alias+"."+strings.TrimPrefix(key, prefix)+"="+value)
		}
	}
	pinned := *u
	pinned.env = env
	return &pinned, alias, config, nil
}

// verifyPushDestination accepts a separate push address only when it shows
// the same branches and tags as the refreshed mirror.
func (u *upstream) verifyPushDestination(ctx context.Context, mirror, pushURL string) error {
	pinned, alias, config, err := u.exactTarget(ctx, pushURL)
	if err != nil {
		return err
	}
	_, refs, err := pinned.listRemote(ctx, alias, false, config)
	if err != nil {
		return fmt.Errorf("could not list the push address of host remote %s", u.remote)
	}
	mirrorRefs, err := localGit(ctx, u.git, mirror, "", "for-each-ref", "--format=%(objectname)\t%(refname)", "refs/heads/", "refs/tags/")
	if err != nil {
		return err
	}
	matches := len(strings.Fields(string(mirrorRefs))) == 2*len(refs)
	for _, line := range strings.Split(strings.TrimSuffix(string(mirrorRefs), "\n"), "\n") {
		if id, ref, ok := strings.Cut(line, "\t"); ok && refs[ref] != id {
			matches = false
		}
	}
	if !matches {
		return fmt.Errorf("the push address of host remote %s does not show the same branches and tags as its fetch address; the relay supports push addresses that reach the same repository", u.remote)
	}
	return nil
}

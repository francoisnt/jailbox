package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

type pushCommand struct {
	RefUpdate
	reason string // refusal before any upstream contact
	forced bool
}

// ProcReceive implements Git's proc-receive hook for a mirror. It decides
// every ref first, publishes allowed updates in one upstream push, and
// reports a result for each ref in request order. Mirror refs never change
// here; the next refresh shows what happened upstream.
func ProcReceive(ctx context.Context, input io.Reader, output io.Writer) error {
	reader := pktReader{input}
	line, flush, err := reader.read()
	version, capabilities, _ := strings.Cut(line, "\x00")
	if err != nil || flush || version != "version=1" {
		return errors.New("unsupported proc-receive protocol")
	}
	atomic := false
	for _, capability := range strings.Fields(capabilities) {
		atomic = atomic || capability == "atomic"
	}
	if _, flush, err := reader.read(); err != nil || !flush {
		return errors.New("invalid proc-receive negotiation")
	}
	if err := writePacket(output, "version=1"); err != nil {
		return err
	}
	if err := writeFlush(output); err != nil {
		return err
	}
	var commands []pushCommand
	for {
		line, flush, err := reader.read()
		if err != nil {
			return err
		}
		if flush {
			break
		}
		fields := strings.SplitN(line, " ", 3)
		if len(fields) != 3 {
			return errors.New("invalid proc-receive command")
		}
		commands = append(commands, pushCommand{RefUpdate: RefUpdate{Old: fields[0], New: fields[1], Ref: fields[2]}})
	}
	remote := os.Getenv(relayRemoteVariable)
	var results []string
	if remote == forwardproto.CheckRemote {
		results = relayCheck(ctx, commands, atomic)
	} else {
		results = relayPush(ctx, commands, atomic)
	}
	for i, command := range commands {
		line := "ok " + command.Ref
		if results[i] != "" {
			line = "ng " + command.Ref + " " + protocolMessage(results[i])
		}
		if err := writePacket(output, line); err != nil {
			return err
		}
	}
	return writeFlush(output)
}

func relayCheck(ctx context.Context, commands []pushCommand, atomic bool) []string {
	state, err := OpenStateLayout(os.Getenv(relayDirVariable))
	if err == nil {
		var m LaunchManifest
		m, err = state.readActiveManifest()
		if err == nil {
			authorization, authErr := m.authorization()
			if authErr == nil && authorization.Check(forwardproto.CheckRemote, "git-receive-pack") == nil {
				results := checkPushedHistory(ctx, state, m, commands)
				if !slices.ContainsFunc(results, func(result string) bool { return result != "" }) {
					fmt.Fprintln(os.Stderr, "jailbox checks passed for the pushed commits only. Nothing was published. A real push or host review can still refuse these commits.")
				} else if atomic {
					for i, result := range results {
						if result == "" {
							results[i] = "another update failed the atomic check"
						}
					}
				}
				return results
			}
		}
	}
	results := make([]string, len(commands))
	for i := range results {
		results[i] = "the Git check is unavailable"
	}
	return results
}

// relayPush returns one refusal reason per command, or "" for accepted refs.
func relayPush(ctx context.Context, commands []pushCommand, atomic bool) []string {
	results := make([]string, len(commands))
	fail := func(reason string) []string {
		for i := range results {
			results[i] = reason
		}
		return results
	}
	state, err := OpenStateLayout(os.Getenv(relayDirVariable))
	if err != nil {
		return fail("the Git relay state is unavailable")
	}
	m, err := state.readActiveManifest()
	if err != nil || m.Mode != ModeDirect {
		return fail("the Git relay does not allow pushes to host remotes")
	}
	remote := os.Getenv(relayRemoteVariable)
	if authorization, err := m.authorization(); err != nil || authorization.Check(remote, "git-receive-pack") != nil {
		return fail("the Git relay does not allow pushes to this remote")
	}
	mirror, err := state.CachePath(MirrorCache, remote)
	if err != nil {
		return fail("the Git relay state is unavailable")
	}
	git := string(m.Git)
	decideUpdates(ctx, git, mirror, m, state.approvals(len(m.Commit)), commands)
	refused := false
	for _, command := range commands {
		refused = refused || command.reason != ""
	}
	for i, command := range commands {
		switch {
		case command.reason != "":
			results[i] = command.reason
		case atomic && refused:
			results[i] = "atomic push refused because another ref was refused"
		}
	}
	if atomic && refused {
		return results
	}
	var allowed []pushCommand
	for _, command := range commands {
		if command.reason == "" {
			allowed = append(allowed, command)
		}
	}
	if len(allowed) == 0 {
		return results
	}
	snapshot, err := hookEnvironment(m.hookPath(mirror))
	if err != nil {
		return fail("the Git relay state is unavailable")
	}
	up := &upstream{git: git, remote: remote, project: string(m.Project), dir: string(snapshot.Dir), env: toStrings(snapshot.Env)}
	// Native user config can change during the operation. Do not publish
	// against addresses or a transport interpretation that changed since
	// advertisement and verification.
	fetchURL, pushURL, network, err := up.addresses(ctx, m, true)
	if err != nil || fetchURL != string(snapshot.FetchURL) || pushURL != string(snapshot.PushURL) || network != snapshot.Network {
		return fail("the upstream Git configuration changed during this push; retry")
	}
	outcomes, started := up.publish(ctx, allowed, atomic, network, pushURL)
	for i, command := range commands {
		if command.reason != "" {
			continue
		}
		outcome, ok := outcomes[command.Ref]
		switch {
		case !started:
			results[i] = fmt.Sprintf("the push to host remote %s failed", remote)
		case !ok:
			// Git can exit normally with no porcelain output after the
			// destination applies the update and loses its status reply.
			results[i] = fmt.Sprintf("the push outcome for host remote %s is unknown", remote)
		case outcome.ok:
		case outcome.remoteRejected && network != "" && outcome.reason != "":
			results[i] = outcome.reason
		case outcome.remoteRejected:
			results[i] = fmt.Sprintf("rejected by host remote %s", remote)
		default:
			results[i] = outcome.reason
		}
	}
	return results
}

// decideUpdates applies the fixed ref rules and push protection. Commits
// already at the destination are those reachable from the mirror's refs.
func decideUpdates(ctx context.Context, git, mirror string, m LaunchManifest, approvals approvalIndex, commands []pushCommand) {
	head, headErr := localGit(ctx, git, mirror, "", "symbolic-ref", "-q", "HEAD")
	if headErr != nil {
		for i := range commands {
			commands[i].reason = "the relay could not establish the destination default branch"
		}
		return
	}
	defaultRef := strings.TrimSuffix(string(head), "\n")
	destination, destinationErr := destinationTips(ctx, git, mirror)
	for i := range commands {
		command := &commands[i]
		reason, err := RefusalReason(ctx, git, mirror, defaultRef, command.RefUpdate, m.Allow)
		switch {
		case err != nil:
			command.reason = "the relay could not check this update"
		case reason != "":
			command.reason = reason
		case zeroID(command.New):
		case destinationErr != nil:
			command.reason = "the relay could not read the destination history"
		default:
			command.reason, command.forced = checkProposed(ctx, git, mirror, *command, destination, m.policy(), approvals)
		}
	}
}

func checkProposed(ctx context.Context, git, mirror string, command pushCommand, destination []string, policy pathpolicy.PathPolicy, approvals approvalIndex) (string, bool) {
	if _, err := localGit(ctx, git, mirror, "", "rev-parse", "--verify", "--quiet", command.New+"^{commit}"); err != nil {
		return "only commits and tags of commits can be pushed through the relay", false
	}
	history, err := CheckHistory(ctx, git, mirror, command.New, destination, policy, approvals)
	if err != nil {
		return "the relay could not check the pushed history", false
	}
	refused := history.refused()
	if len(refused) > 0 {
		return protectionReason(refused), false
	}
	if zeroID(command.Old) {
		return "", false
	}
	if strings.HasPrefix(command.Ref, "refs/tags/") {
		return "", true
	}
	err = gitCommand(ctx, git, mirror, "", "--no-replace-objects", "--git-dir="+mirror,
		"merge-base", "--is-ancestor", command.Old, command.New).Run()
	var exit *exec.ExitError
	if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
		return "the relay could not check this update", false
	}
	return "", err != nil
}

// protectionReason bounds the one-line Git push response.
func protectionReason(refused HistoryResult) string {
	return describeProtection(refused, 3, 12)
}

func allProtectionReasons(refused HistoryResult) string {
	return describeProtection(refused, -1, 64)
}

func describeProtection(refused HistoryResult, limit, idLength int) string {
	var reasons []string
	total := 0
	for _, comparison := range refused {
		total += len(comparison.Violations)
		for _, violation := range comparison.Violations {
			if limit >= 0 && len(reasons) >= limit {
				break
			}
			rule := "read-only"
			suffix := ""
			switch violation.Class {
			case pathpolicy.Review:
				rule = "review-required"
				suffix = " (needs host review)"
			case pathpolicy.Hidden:
				rule = "hidden"
			}
			reasons = append(reasons, fmt.Sprintf("commit %s changes %s path %s%s%s",
				comparison.Commit[:min(idLength, len(comparison.Commit))], rule, strconv.QuoteToASCII(violation.Path),
				comparison.parentDescription(), suffix))
		}
	}
	if total > len(reasons) {
		reasons = append(reasons, fmt.Sprintf("and %d more protected changes", total-len(reasons)))
	}
	return strings.Join(reasons, "; ") + protectionRulesReference
}

const protectionRulesReference = ". See " + pathpolicy.RulesFile + " in the sandbox"

// destinationTips lists the commits the mirror's refs point at, peeling tags.
func destinationTips(ctx context.Context, git, repository string) ([]string, error) {
	output, err := localGit(ctx, git, repository, "", "for-each-ref", "--format=%(objectname) %(objecttype) %(*objecttype)", "refs/heads/", "refs/tags/")
	if err != nil {
		return nil, err
	}
	var tips []string
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && validObjectID(fields[0]) && (fields[1] == "commit" || len(fields) == 3 && fields[2] == "commit") {
			tips = append(tips, fields[0])
		}
	}
	return tips, nil
}

// Git's own local rejection reasons, such as "non-fast-forward" or "stale
// info", are fixed phrases. Anything else is not forwarded.
var localRejections = []string{
	"non-fast-forward", "fetch first", "stale info", "already exists",
	"needs force", "remote ref updated since checkout", "atomic push failed",
	"no match",
}

type pushOutcome struct {
	ok             bool
	remoteRejected bool
	reason         string
}

// publish sends all allowed updates in one native push. Forced updates and deletions carry
// a lease on the advertised value; atomicity is never downgraded. Results
// come from the porcelain per-ref lines, never from Git's error output.
func (u *upstream) publish(ctx context.Context, commands []pushCommand, atomic bool, network, pushURL string) (map[string]pushOutcome, bool) {
	pinned, target, config, err := u.exactTarget(ctx, pushURL)
	if err != nil {
		return nil, false
	}
	args := append(config, "push", "--porcelain", "--no-verify", "--no-recurse-submodules", "--no-mirror")
	if atomic {
		args = append(args, "--atomic")
	}
	for _, command := range commands {
		if command.forced || zeroID(command.New) {
			args = append(args, "--force-with-lease="+command.Ref+":"+command.Old)
		}
	}
	args = append(args, target)
	for _, command := range commands {
		if zeroID(command.New) {
			args = append(args, ":"+command.Ref)
		} else {
			args = append(args, command.New+":"+command.Ref)
		}
	}
	cmd := pinned.command(ctx, args...)
	if network != "" {
		// Do not mutate the reusable configuration slice.
		cmd.Env = append(slices.DeleteFunc(slices.Clone(cmd.Env), func(entry string) bool {
			return strings.HasPrefix(entry, "GIT_ALLOW_PROTOCOL=")
		}), "GIT_ALLOW_PROTOCOL="+network)
	}
	output, _ := cmd.Output()
	return parsePorcelain(string(output)), cmd.Process != nil
}

// parsePorcelain reads "<flag>\t<from>:<to>\t<summary> (<reason>)" lines.
// The "To <url>" line and anything else is ignored.
func parsePorcelain(output string) map[string]pushOutcome {
	outcomes := make(map[string]pushOutcome)
	for record := range strings.Lines(output) {
		line, complete := strings.CutSuffix(record, "\n")
		if !complete {
			break
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) != 3 || len(fields[0]) != 1 {
			continue
		}
		_, ref, ok := strings.Cut(fields[1], ":")
		if !ok || !strings.HasPrefix(ref, "refs/") {
			continue
		}
		summary := fields[2]
		reason := ""
		if open := strings.Index(summary, " ("); open >= 0 && strings.HasSuffix(summary, ")") {
			reason = summary[open+2 : len(summary)-1]
		}
		switch fields[0] {
		case " ", "+", "-", "*", "=":
			outcomes[ref] = pushOutcome{ok: true}
		case "!":
			if strings.HasPrefix(summary, "[remote failure]") {
				continue // no destination confirmation for this ref
			}
			outcome := pushOutcome{remoteRejected: strings.HasPrefix(summary, "[remote rejected]"), reason: reason}
			if !outcome.remoteRejected && !slices.Contains(localRejections, reason) {
				outcome.reason = "rejected"
			}
			outcomes[ref] = outcome
		}
	}
	return outcomes
}

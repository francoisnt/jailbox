package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// The default local inspection and preparation operations do not use the
// caller's Git context, user configuration, credentials or remote transports.
func gitCommand(ctx context.Context, git, directory, protocols string, args ...string) *relayCommand {
	cmd := newRelayCommand(ctx, git, args...)
	cmd.Dir = directory
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ALLOW_PROTOCOL="+protocols, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0")
	if directories, ok := ctx.Value(objectDirectoriesKey{}).([]string); ok && len(directories) != 0 {
		cmd.Env = append(cmd.Env, alternateObjectEnvironment(directories))
	}
	return cmd
}

// These local, read-only queries do not need
// configured programs, optional index writes, or any remote transport.
// An empty monitor disables it on every supported Git: before Git 2.36,
// core.fsmonitor=false names a program called "false" to run.
func localInspection(ctx context.Context, git, root string, args ...string) *relayCommand {
	cmd := gitCommand(ctx, git, root, "", append([]string{
		"--no-replace-objects", "-c", "core.fsmonitor=", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.untrackedCache=false",
	}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	return cmd
}

// optionalConfig applies only to config queries where a silent exit 1
// with no output means no match.
func optionalConfig(cmd *relayCommand) ([]byte, error) {
	output, err := inspectionOutput(cmd)
	if canceled := cmd.ctx.Err(); canceled != nil {
		return nil, canceled
	}
	if len(output) == 0 && exitCode(err, 1) {
		return nil, nil
	}
	return output, err
}

func inspectionOutput(cmd *relayCommand) ([]byte, error) {
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	output, err := cmd.Output()
	// Git may succeed with only part of its ignore policy after warning
	// about an unreadable source. A diagnostic makes the result unusable,
	// including a status that would ordinarily mean absence.
	if diagnostics.Len() != 0 {
		return nil, errors.New("Git reported a diagnostic during inspection")
	}
	return output, err
}

// Git before GIT_NO_LAZY_FETCH can start a fetch and rewrite local config
// even when all transports are forbidden. Read objects through a private bare
// repository with no remotes. Only the object directory is shared.
type inspectionStore struct {
	dir, objects string
}

func openInspectionStore(ctx context.Context, git, root string) (inspectionStore, error) {
	data, err := inspectionOutput(localInspection(ctx, git, root, "--git-dir=.git", "rev-parse", "--show-object-format", "--path-format=absolute", "--git-path", "objects"))
	format, objects, ok := strings.Cut(strings.TrimSuffix(string(data), "\n"), "\n")
	if err != nil || !ok || (format != "sha1" && format != "sha256") || !filepath.IsAbs(objects) {
		return inspectionStore{}, errors.New("could not locate the host repository's Git objects")
	}
	base, err := hostinputs.TemporaryRoot(root)
	if err != nil {
		return inspectionStore{}, err
	}
	dir, err := os.MkdirTemp(base, "jailbox-inspect-")
	if err != nil {
		return inspectionStore{}, err
	}
	if err := gitCommand(ctx, git, dir, "", "init", "--bare", "--template=", "--object-format="+format).runWrite(); err != nil {
		return inspectionStore{}, errors.Join(err, os.RemoveAll(dir))
	}
	return inspectionStore{dir, objects}, nil
}

func (s inspectionStore) command(ctx context.Context, git string, args ...string) *relayCommand {
	return localInspection(withObjectDirectories(ctx, []string{s.objects}), git, s.dir, args...)
}

// Worktree inspection restores the host ignore sources for the dirty-work warning.
func worktreeInspection(ctx context.Context, git, root string, args ...string) ([]byte, error) {
	cmd := localInspection(ctx, git, root, args...)
	var env []string
	for _, entry := range cmd.Env {
		if !strings.HasPrefix(entry, "GIT_CONFIG_GLOBAL=") && !strings.HasPrefix(entry, "GIT_CONFIG_NOSYSTEM=") {
			env = append(env, entry)
		}
	}
	for _, key := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	cmd.Env = env
	return inspectionOutput(cmd)
}

func exitCode(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

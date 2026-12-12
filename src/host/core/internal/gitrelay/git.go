package gitrelay

import (
	"context"
	"os"
	"strings"
)

// The default local inspection and preparation operations do not use the
// caller's Git context, user configuration, credentials or remote transports.
// Hidden-path inspection selectively restores the effective ignore sources.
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

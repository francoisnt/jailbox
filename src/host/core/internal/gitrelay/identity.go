package gitrelay

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Only the checkout behind a relay is trusted for repository discovery.
// Direct mounts use explicit global files from /, with even Git's early
// configuration reads isolated from the user's includes.
func writeIdentity(ctx context.Context, project string, relay bool, out io.Writer) error {
	root, err := filepath.EvalSymlinks(project)
	if err != nil || !filepath.IsAbs(root) {
		return nil
	}
	git, err := filepath.EvalSymlinks(hostGit())
	if err != nil || !filepath.IsAbs(git) || atOrBelow(git, root) {
		return nil
	}

	values := make(map[string]string)
	if relay {
		readIdentity(ctx, git, root, "", values)
	} else {
		for _, path := range globalIdentityFiles() {
			if !filepath.IsAbs(path) || atOrBelow(filepath.Clean(path), root) {
				continue
			}
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil || atOrBelow(resolved, root) {
				continue
			}
			if info, err := os.Stat(resolved); err == nil && info.Mode().IsRegular() {
				readIdentity(ctx, git, "/", resolved, values)
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}

	// Quote Git config strings, including any trailing newlines in the value.
	escape := strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\t", "\\t", "\b", "\\b")
	var config strings.Builder
	for _, field := range []string{"name", "email"} {
		if value := values["user."+field]; value != "" {
			if config.Len() == 0 {
				config.WriteString("[user]\n")
			}
			fmt.Fprintf(&config, "\t%s = \"%s\"\n", field, escape.Replace(value))
		}
	}
	_, err = io.WriteString(out, config.String())
	return err
}

func globalIdentityFiles() []string {
	if path, ok := os.LookupEnv("GIT_CONFIG_GLOBAL"); ok {
		return []string{path}
	}
	home := os.Getenv("HOME")
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	return []string{filepath.Join(xdg, "git", "config"), filepath.Join(home, ".gitconfig")}
}

func readIdentity(ctx context.Context, git, dir, file string, values map[string]string) {
	args := []string{"--no-pager", "-c", "core.fsmonitor=", "-c", "core.hooksPath=" + os.DevNull, "config", "--null"}
	if file != "" {
		args = append(args, "--file", file, "--no-includes")
	}
	cmd := gitCommand(ctx, git, dir, "", append(args, "--get-regexp", `^user\.(name|email)$`)...)
	if file == "" {
		// Restore only the global source. Git applies conditional includes
		// and worktree overrides, without system or command-scope settings.
		cmd.Env = slices.DeleteFunc(cmd.Env, func(s string) bool { return strings.HasPrefix(s, "GIT_CONFIG_GLOBAL=") })
		if path, ok := os.LookupEnv("GIT_CONFIG_GLOBAL"); ok {
			cmd.Env = append(cmd.Env, "GIT_CONFIG_GLOBAL="+path)
		}
	}
	data, err := cmd.Output()
	if err != nil {
		return // Discovery is optional. Never consume partial output.
	}
	// Git emits key LF value NUL in increasing precedence order.
	for record := range strings.SplitSeq(strings.TrimSuffix(string(data), "\x00"), "\x00") {
		key, value, _ := strings.Cut(record, "\n")
		values[key] = value
	}
}

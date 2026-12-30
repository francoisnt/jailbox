package wrapper

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

var variable = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]*$")

func reserved(key string, filtered bool) bool {
	switch key {
	case "HOME", "USER", "LOGNAME", "SHELL", "HOSTNAME", "PWD", "TERM",
		"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR",
		"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_CONFIG":
		return true
	case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy":
		return filtered
	}
	return strings.HasPrefix(key, "SSH_") || strings.HasPrefix(key, "JAILBOX_")
}

func safePath(path string) bool {
	for dir := range strings.SplitSeq(path, ":") {
		if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n") {
			return false
		}
	}
	return true
}

func imageEnvironment(entries []string, filtered bool, warnings io.Writer) map[string]string {
	env := make(map[string]string)
	seen := make(map[string]bool)
	for i := len(entries) - 1; i >= 0; i-- {
		key, value, ok := strings.Cut(entries[i], "=")
		if seen[key] || reserved(key, filtered) {
			continue
		}
		seen[key] = true
		// Bash changes SHLVL itself. Importing it can make SSH commands
		// skip .bashrc and read BASH_ENV instead.
		if key == "SHLVL" {
			fmt.Fprintln(warnings, `Warning: omitted development image setting "SHLVL". Leave the shell nesting level to Bash.`)
			continue
		}
		// Linux limits each exec string to 32 pages. Leave room for the
		// private prefix on settings delayed until after Bash starts.
		if !ok || !variable.MatchString(key) || strings.ContainsRune(value, 0) ||
			len(entries[i]) >= 128*1024-32 || key == "PATH" && !safePath(value) {
			fmt.Fprintf(warnings, "Warning: omitted development image setting %q. Check its name, length and value in the image.\n", key)
			continue
		}
		env[key] = value
	}
	if path, ok := env["PATH"]; ok {
		env["JAILBOX_IMAGE_PATH"] = path
	} else {
		fmt.Fprintln(warnings, "Warning: using the SSH PATH. Set PATH to absolute directories in the development image.")
	}
	return env
}

// OpenSSH invokes the account shell with -c or with a leading dash for
// login. Replace this short-lived process with Bash, leaving the command,
// descriptors, terminal and ordinary startup files to Bash. Image values
// never enter the SSH configuration or a shell command.
func Shell(args []string) error {
	// Only sshd supplies this one-shot marker. A tool invoking the registered
	// shell inside a session must keep the developer's current environment.
	if filtered, initial := os.LookupEnv("JAILBOX_FILTERED"); initial {
		if err := os.Unsetenv("JAILBOX_FILTERED"); err != nil {
			return err
		}
		if err := initializeSession(args, filtered == "yes"); err != nil {
			return err
		}
	} else if _, ok := os.LookupEnv("JAILBOX_IMAGE_PATH"); ok {
		// A nested login through the registered shell should restore the
		// caller's path after /etc/profile, including any activated tools.
		if err := os.Setenv("JAILBOX_IMAGE_PATH", os.Getenv("PATH")); err != nil {
			return err
		}
	}
	if strings.HasPrefix(args[0], "-") {
		args[0] = "-bash"
	} else {
		args[0] = "bash"
	}
	return syscall.Exec("/bin/bash", args, os.Environ())
}

func initializeSession(args []string, filtered bool) error {
	data, err := os.ReadFile("/usr/local/lib/jailbox/image-env.json")
	if err != nil {
		return err
	}
	var entries []string
	if json.Unmarshal(data, &entries) != nil {
		return fmt.Errorf("invalid development image environment; rebuild the wrapper")
	}
	operation := ""
	if len(args) == 3 && args[1] == "-c" {
		if op, ok := strings.CutPrefix(args[2], forwardproto.ContainerHelper+" "+buildversion.Version+" "); ok {
			operation = op
		}
	}
	var warnings io.Writer = io.Discard
	if operation == "readiness launch" || operation == "readiness reuse" {
		warnings = os.Stderr
	}
	env := imageEnvironment(entries, filtered, warnings)
	env["SHELL"] = "/bin/bash"
	// The SSH shell must not consume a helper's input. The exec helper
	// restores these defaults before its privileged-mode Bash exec.
	if operation != "" {
		for _, key := range []string{"BASH_ENV", "ENV"} {
			if value, ok := env[key]; ok {
				env["JAILBOX_"+key] = value
				delete(env, key)
			}
		}
	}
	for key, value := range env {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	return nil
}

func RestoreStartup() error {
	for _, key := range []string{"BASH_ENV", "ENV"} {
		if value, ok := os.LookupEnv("JAILBOX_" + key); ok {
			if _, set := os.LookupEnv(key); !set {
				if err := os.Setenv(key, value); err != nil {
					return err
				}
			}
			if err := os.Unsetenv("JAILBOX_" + key); err != nil {
				return err
			}
		}
	}
	return nil
}

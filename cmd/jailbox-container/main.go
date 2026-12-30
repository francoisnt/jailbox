package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/downloader"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/forwardclient"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/imagegit"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/projectpermissions"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/readiness"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/relayconfig"
	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/wrapper"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

// Private git-config status consumed by the host's relay launch code.
const checkRemoteCollisionStatus = 3

// Keep only inputs owned by the operation. In particular, Git hooks can
// run against a temporary index or a separate object directory.
func managementEnvironment(operation string) map[string]string {
	var keep []string
	switch operation {
	case "start":
		keep = []string{"JAILBOX_RUNTIME_VERSION", "JAILBOX_SSH_PROXY_URL"}
	case "git", "check-commit":
		keep = []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE",
			"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_SHALLOW_FILE", forwardproto.CheckTipEnv,
			"GIT_ALLOW_PROTOCOL", "GIT_PROTOCOL_FROM_USER", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT"}
		// Keep Git's per-invocation settings, including protocol restrictions
		// and push.negotiate. The check transfer pins its own endpoint.
		for _, entry := range os.Environ() {
			key, _, _ := strings.Cut(entry, "=")
			if strings.HasPrefix(key, "GIT_CONFIG_KEY_") || strings.HasPrefix(key, "GIT_CONFIG_VALUE_") {
				keep = append(keep, key)
			}
		}
	case "downloader":
		keep = []string{"HOME"}
	}
	env := map[string]string{"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/home/jailbox"}
	for _, key := range keep {
		if value, ok := os.LookupEnv(key); ok {
			env[key] = value
		}
	}
	return env
}

func management(operation string) {
	env := managementEnvironment(operation)
	os.Clearenv()
	for key, value := range env {
		if err := os.Setenv(key, value); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

func main() {
	if strings.TrimPrefix(filepath.Base(os.Args[0]), "-") == "jailbox-shell" {
		fmt.Fprintln(os.Stderr, "Error:", wrapper.Shell(os.Args))
		os.Exit(1)
	}
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "bootstrap" {
		// The image records the version that built it.
		args = []string{os.Getenv("JAILBOX_RUNTIME_VERSION"), "start"}
	}
	if len(args) < 2 {
		os.Exit(2)
	}
	if err := buildversion.Check(args[0]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	switch args[1] {
	case "readiness", "exec", "git-session":
		if err := wrapper.RestoreStartup(); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	case "setup", "version":
		// Build-time setup and real session observations keep their inputs.
	default:
		management(args[1])
	}
	var err error
	switch args[1] {
	case "setup":
		if len(args) != 3 {
			os.Exit(2)
		}
		err = wrapper.Setup(args[2])
	case "start":
		err = wrapper.Start()
	case "downloader":
		err = downloader.Sync(args[2:], false)
	case "proxy-ready":
		if len(args) != 5 {
			os.Exit(2)
		}
		err = readiness.Proxy(args[2], args[3], args[4], os.Stdout)
	case "readiness":
		if err := readiness.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	case "version":
		return
	case "exec":
		if len(args) == 4 {
			command, err := argv.Decode(args[3])
			if err == nil {
				// Retain Bash's executable lookup and text-file fallback.
				code := `cd "$1" || exit 1
shift
exec -- "$@"`
				bash := []string{"/bin/bash", "--norc", "-pc", code, "jailbox-exec", args[2]}
				fmt.Fprintln(os.Stderr, "Error:", syscall.Exec(bash[0], append(bash, command...), os.Environ()))
				os.Exit(1)
			}
		}
		fmt.Fprintln(os.Stderr, "Error: invalid jailbox exec frame")
		os.Exit(2)
	case "hold":
		if _, err := io.WriteString(os.Stdout, forwardproto.TunnelReady); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	case "git":
		os.Exit(forwardclient.Relay(args[2:]))
	case "check-commit":
		if err := relayconfig.CheckCommit(os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	case "reconcile-permissions":
		if err := projectpermissions.Run(os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, "Warning: could not reconcile sandbox project file permissions:", err)
		}
	case "review-upload":
		git, lookupErr := imagegit.Path()
		if lookupErr != nil {
			err = lookupErr
		} else {
			err = syscall.Exec(git, []string{git, "upload-pack", forwardproto.Project}, os.Environ())
		}
	case "git-session":
		hooks, checkErr := relayconfig.Observe(os.Stderr)
		management("git-hooks")
		if hooks != nil {
			if err := relayconfig.UpdateHooks(hooks, os.Stderr); err != nil {
				fmt.Fprintln(os.Stderr, "Warning: could not synchronize advisory Git hooks.")
			}
		}
		if checkErr != nil {
			os.Exit(1)
		}
		fmt.Println("ok")
	case "git-config":
		if len(args) != 2 {
			os.Exit(2)
		}
		if err := relayconfig.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			if errors.Is(err, relayconfig.ErrCheckRemoteCollision) {
				os.Exit(checkRemoteCollisionStatus)
			}
			os.Exit(1)
		}
	case "probe":
		if len(args) != 3 {
			os.Exit(2)
		}
		if err := forwardclient.Probe(args[2], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "Error:", err)
			os.Exit(1)
		}
	default:
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/francoisnt/jailbox/container/internal/forwardclient"
	"github.com/francoisnt/jailbox/container/internal/projectpermissions"
	"github.com/francoisnt/jailbox/container/internal/readiness"
	"github.com/francoisnt/jailbox/container/internal/relayconfig"
	"github.com/francoisnt/jailbox/internal/argv"
	"github.com/francoisnt/jailbox/internal/buildversion"
	"github.com/francoisnt/jailbox/internal/forwardproto"
)

// Private git-config status consumed by the host's relay launch code.
const checkRemoteCollisionStatus = 3

func main() {
	args := os.Args[1:]
	if len(args) < 2 {
		os.Exit(2)
	}
	if err := buildversion.Check(args[0]); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	switch args[1] {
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
				bash := []string{"/bin/bash", "-pc", code, "jailbox-exec", args[2]}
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
}

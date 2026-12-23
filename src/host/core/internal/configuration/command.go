package configuration

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// Run serves the remaining shell callers. Only operations that consume
// launch policy may inspect the machine environment.
func Run(version, op string, args []string, out io.Writer) error {
	invalid := errors.New("invalid configuration arguments")
	switch op {
	case "project-identity":
		if len(args) != 1 || args[0] == "" {
			return invalid
		}
		id := hostinputs.ProjectID(args[0])
		_, err := fmt.Fprintf(out, "%s\t%s\n", id, resourcePrefix(args[0], id))
		return err
	case "project-boundary":
		if len(args) != 3 {
			return invalid
		}
		return boundary(args[0], args[1], args[2])
	case "setup-generation":
		if len(args) != 1 {
			return invalid
		}
		pub, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "%x\n", sha256.Sum256(pub))
		return err
	case "setup-interpreter":
		if len(args) != 2 {
			return invalid
		}
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer f.Close()
		return shebang(f, args[1])
	}
	c, err := Load(os.Environ())
	if err != nil {
		return err
	}
	var result string
	switch op {
	case "config-load":
		var records strings.Builder
		for _, key := range configapi.ScalarKeys {
			fmt.Fprintf(&records, "%s\t%s\n", key, c.Scalars[key])
		}
		for _, key := range configapi.ArrayKeys {
			fmt.Fprintf(&records, "%s\t%d\n", key, len(c.Arrays[key]))
			for _, item := range c.Arrays[key] {
				fmt.Fprintln(&records, item)
			}
		}
		result = records.String() + "end\n"
	case "build-inputs":
		if len(args) != 1 {
			return invalid
		}
		s, err := c.selectBuild(args[0], "build")
		if err != nil {
			return err
		}
		result = s.input + "\n" + s.path + "\n" + s.context + "\n"
	case "setup-check":
		if len(args) != 1 || c.Scalars["HOME_SETUP_SCRIPT"] == "" {
			return invalid
		}
		root, err := os.OpenRoot(args[0])
		if err != nil {
			return err
		}
		defer root.Close()
		return c.setup(root, "HOME_SETUP_SCRIPT", "initialize")
	case "config-readonly", "config-policy", "config-digest":
		if len(args) < 2 || args[1] != "true" && args[1] != "false" {
			return invalid
		}
		project, relay := args[0], args[1] == "true"
		switch op {
		case "config-readonly":
			return c.checkReadonly(project, relay)
		case "config-policy":
			if len(args) != 4 {
				return invalid
			}
			result, err = c.policy(project, args[2], args[3], relay)
		case "config-digest":
			if len(args) != 3 || args[2] != "launch" && args[2] != "attach" {
				return invalid
			}
			s, selectErr := c.selectBuild(project, args[2])
			if selectErr != nil {
				return selectErr
			}
			digest, digestErr := c.Digest(version, relay, s.path)
			if digestErr != nil {
				return digestErr
			}
			result = digest + "\n" + s.input + "\n" + s.path + "\n"
		}
	default:
		return invalid
	}
	if err != nil {
		return err
	}
	_, err = io.WriteString(out, result)
	return err
}

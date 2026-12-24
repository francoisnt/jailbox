package pathpolicy

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

const (
	RuntimeDirectory = "/run/jailbox"
	RulesFileName    = "path-policy.txt"
	RulesFile        = RuntimeDirectory + "/" + RulesFileName
	policyHeading    = "Path rules (tab-separated records)"
)

var hexID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// WriteRulesFile renders the launch policy shown to sandbox users.
func WriteRulesFile(out io.Writer, policy PathPolicy, mode, digest, commit string) error {
	relay := mode != "off"
	if (mode != "off" && mode != "hold" && mode != "direct") ||
		!hexID.MatchString(digest) || len(digest) != 64 ||
		(relay && !hexID.MatchString(commit)) || (!relay && commit != "") {
		return errors.New("invalid launch metadata for path-policy rules")
	}
	if commit == "" {
		commit = "not recorded"
	}
	if _, err := fmt.Fprintf(out, `Jailbox project path policy

Agents: Do not edit protected files or change their permissions. If a task
requires changing one, ask the host developer to make the change or adjust
the rules and relaunch. For review-required files, ask the host developer to
review and approve your changes.

These rules were fixed at launch and may differ from configuration in the
sandbox. They do not identify the exact source file or its uncommitted contents.
Configuration digest: %s
Host commit: %s
Git relay: %s
`, digest, commit, mode); err != nil {
		return err
	}
	if relay {
		if _, err := fmt.Fprintf(out, `
Agents: Before handing off work, verify the destination and run git push %s HEAD.
A pass covers committed history only. The relay's check endpoint publishes nothing.
A manual push redirected elsewhere can publish.

The relay enforces publication. Local file permissions are advisory: tools
and file owners can override them, and owners can remove the Git hooks.
Git rewrites can leave files writable until the next launch. Ignored,
untracked files are skipped until added; publication still checks their names.
Directories, .git, non-regular files and unresolved conflicts are skipped or
left writable. Files inside nested repositories and submodules keep their
permissions. Hidden names affect publication and keep their ordinary local
permissions. Local matching uses literal paths. Publication also checks
canonical caseless Unicode aliases and changes to ancestors.

Effective local file permissions (ro = owner write cleared, rw = owner write set)
`, forwardproto.CheckRemote); err != nil {
			return err
		}
	} else if _, err := fmt.Fprint(out, `
The project mounts enforce local access. Relay publication checks are inactive.

Effective local mounts (ro = read-only, rw = read-write, hidden = masked)
`); err != nil {
		return err
	}
	boundaries := policy.hostMounts()
	if relay {
		boundaries = policy.cloneClassifier().effectiveRules(func(class PathClass) PathClass {
			return pathOutcomes[class].advisory
		})
	}
	root := "ro"
	if policy.RootWritable {
		root = "rw"
	}
	if _, err := fmt.Fprintf(out, "%s\t.\n", root); err != nil {
		return err
	}
	for _, rule := range boundaries {
		if _, err := fmt.Fprintf(out, "%s\t%s\n", ruleNames[rule.Class], rule.Path); err != nil {
			return err
		}
	}
	if relay {
		if _, err := fmt.Fprintln(out, "\nPublication outcomes\tSandbox push\tHost fetch and jailbox-check"); err != nil {
			return err
		}
		labels := [...]string{PublicationAllowed: "allowed", PublicationNeedsApproval: "needs host approval", PublicationProhibited: "refused"}
		for class := PathClass(0); class < pathClassCount; class++ {
			outcome := labels[class.Publication()]
			push := outcome
			if mode == "hold" {
				push = labels[PublicationProhibited]
			}
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\n", ruleNames[class], push, outcome); err != nil {
				return err
			}
		}
	}
	if _, err := fmt.Fprintf(out, `
For publication and masking, a hidden rule wins over every other rule at
or below its path. Otherwise, the most specific rule wins, with ties
resolved in order of ro, review, then rw. Anchors add review to otherwise
writable paths without granting access.

%s
`+"root\t%t\n", policyHeading, policy.RootWritable); err != nil {
		return err
	}
	return writeRules(out, policy.publicationClassifier(relay), "")
}

// ReadRulesFile reads the declarations from the same immutable file shown to
// sandbox users. Relay-off rules are never used for permission changes.
func ReadRulesFile(input io.Reader) (PathPolicy, bool, error) {
	reader := bufio.NewReader(input)
	var mode string
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return PathPolicy{}, false, err
		}
		line = strings.TrimSuffix(line, "\n")
		if value, ok := strings.CutPrefix(line, "Git relay: "); ok {
			mode = value
		}
		if line == policyHeading {
			if mode != "off" && mode != "hold" && mode != "direct" {
				return PathPolicy{}, false, errors.New("missing or invalid launch relay mode")
			}
			policy, err := ReadPolicy(reader)
			return policy.PathPolicy, mode != "off", err
		}
	}
}

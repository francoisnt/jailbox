package pathpolicy

import (
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"
)

// effectiveRules emits only boundaries at which the requested outcome
// changes. The root and all original declaration paths are considered,
// including anchors under writable exceptions.
func (policy Classifier) effectiveRules(outcome func(PathClass) PathClass) []Rule {
	paths := make(map[string]bool)
	for _, rule := range policy.rules {
		paths[rule.Path] = true
	}
	for _, anchor := range policy.anchors {
		paths[anchor] = true
	}
	var names []string
	for path := range paths {
		names = append(names, path)
	}
	sort.Strings(names)
	var rules []Rule
	for _, path := range names {
		inherited := outcome(policy.rootClass())
		if slash := strings.LastIndex(path, "/"); slash >= 0 {
			inherited = outcome(policy.classAt(path[:slash]))
		}
		if class := outcome(policy.classAt(path)); class != inherited {
			rules = append(rules, Rule{class, path})
		}
	}
	return rules
}

// PublicationOutcome applies to review fetches, explicit checks and direct
// pushes. Hold mode separately refuses sandbox publication.
type PublicationOutcome int

const (
	PublicationProhibited PublicationOutcome = iota
	PublicationAllowed
	PublicationNeedsApproval
)

// Hidden names are omitted before classifying local clone files. Their
// ordinary outcome comes from the remaining rules.
var pathOutcomes = map[PathClass]struct {
	hostMount   PathClass
	advisory    PathClass
	publication PublicationOutcome
}{
	Writable: {Writable, Writable, PublicationAllowed},
	Review:   {ReadOnly, Writable, PublicationNeedsApproval},
	ReadOnly: {ReadOnly, ReadOnly, PublicationProhibited},
	Hidden:   {Hidden, Hidden, PublicationProhibited},
}

// Publication returns the declared outcome. Unknown classes deny publication.
func (class PathClass) Publication() PublicationOutcome {
	return pathOutcomes[class].publication
}

var ruleNames = map[PathClass]string{
	Writable: "rw", Review: "review", ReadOnly: "ro", Hidden: "hidden",
}

func (policy PathPolicy) cloneClassifier() Classifier {
	policy.Hidden = nil
	return policy.literalClassifier()
}

// AdvisoryReadOnly returns a decision for an individual regular worktree file.
// Publication separately considers aliases and protected descendants.
func (policy PathPolicy) AdvisoryReadOnly() func(string) bool {
	classifier := policy.cloneClassifier()
	return func(path string) bool {
		return !atOrBelow(path, ".git") && pathOutcomes[classifier.classAt(path)].advisory == ReadOnly
	}
}

func (policy PathPolicy) publicationClassifier(relay bool) Classifier {
	// Preserve the relay's existing publication classification for .git.
	if relay && !policy.RootWritable {
		policy.Writable = append(slices.Clone(policy.Writable), ".git")
	}
	return policy.literalClassifier()
}

func (policy PathPolicy) hostMounts() []Rule {
	return policy.literalClassifier().effectiveRules(func(class PathClass) PathClass {
		return pathOutcomes[class].hostMount
	})
}

// WriteResolvedPolicy provides publication declarations and effective bind
// mounts to the host. The relay needs only the writable clone bind.
func WriteResolvedPolicy(input io.Reader, output io.Writer, relay bool) error {
	declarations, err := ReadPolicy(input)
	if err != nil {
		return err
	}
	for class := PathClass(0); class < pathClassCount; class++ {
		if _, ok := pathOutcomes[class]; !ok || ruleNames[class] == "" {
			return fmt.Errorf("missing path-policy outcome for class %d", class)
		}
	}
	policy := declarations.PathPolicy
	if _, err := fmt.Fprintf(output, "root\t%t\nmount-root\t%t\n", policy.RootWritable, relay || policy.RootWritable); err != nil {
		return err
	}
	if err := writeRules(output, policy.publicationClassifier(relay), ""); err != nil {
		return err
	}
	if !relay {
		for _, rule := range policy.hostMounts() {
			if _, err := fmt.Fprintf(output, "mount-%s\t%s\n", ruleNames[rule.Class], rule.Path); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeRules(output io.Writer, classifier Classifier, prefix string) error {
	for _, rule := range classifier.rules {
		if _, err := fmt.Fprintf(output, "%s%s\t%s\n", prefix, ruleNames[rule.Class], rule.Path); err != nil {
			return err
		}
	}
	for _, anchor := range classifier.anchors {
		if _, err := fmt.Fprintf(output, "%sanchor\t%s\n", prefix, anchor); err != nil {
			return err
		}
	}
	return nil
}

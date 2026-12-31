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

var pathOutcomes = map[PathClass]struct {
	advisory    PathClass
	publication PublicationOutcome
}{
	Writable: {Writable, PublicationAllowed},
	Review:   {Writable, PublicationNeedsApproval},
	ReadOnly: {ReadOnly, PublicationProhibited},
}

// Publication returns the declared outcome. Unknown classes deny publication.
func (class PathClass) Publication() PublicationOutcome {
	return pathOutcomes[class].publication
}

var ruleNames = map[PathClass]string{
	Writable: "rw", Review: "review", ReadOnly: "ro",
}

// AdvisoryReadOnly returns a decision for an individual regular worktree file.
// Publication separately considers aliases and protected descendants.
func (policy PathPolicy) AdvisoryReadOnly() func(string) bool {
	classifier := policy.literalClassifier()
	return func(path string) bool {
		return !atOrBelow(path, ".git") && pathOutcomes[classifier.classAt(path)].advisory == ReadOnly
	}
}

// Resolved pairs publication rules with advisory clone permissions.
type Resolved struct {
	Publication   PathPolicy
	ExplicitPaths []string
	local         []Rule
}

func (d Declarations) Resolve() (Resolved, error) {
	for class := PathClass(0); class < pathClassCount; class++ {
		if _, ok := pathOutcomes[class]; !ok || ruleNames[class] == "" {
			return Resolved{}, fmt.Errorf("missing path-policy outcome for class %d", class)
		}
	}
	p := Resolved{Publication: d.PathPolicy, ExplicitPaths: d.ExplicitPaths}
	// The metadata lane affects publication only, never local file permissions.
	if !d.RootWritable {
		p.Publication.Writable = append(slices.Clone(d.Writable), ".git")
	}
	p.local = d.literalClassifier().effectiveRules(func(class PathClass) PathClass { return pathOutcomes[class].advisory })
	return p, nil
}

func writeRules(output io.Writer, classifier Classifier) error {
	for _, rule := range classifier.rules {
		if _, err := fmt.Fprintf(output, "%s\t%s\n", ruleNames[rule.Class], rule.Path); err != nil {
			return err
		}
	}
	for _, anchor := range classifier.anchors {
		if _, err := fmt.Fprintf(output, "anchor\t%s\n", anchor); err != nil {
			return err
		}
	}
	return nil
}

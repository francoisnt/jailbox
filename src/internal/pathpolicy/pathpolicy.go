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

// Resolved describes a single inspection of the project. With the relay,
// local rules describe advisory permissions and only the clone root is bound.
type Resolved struct {
	Publication             PathPolicy
	ExplicitPaths           []string
	Writable                bool
	Overlays                []Rule
	ReadOnly, Write, Hidden []string
	local                   []Rule
	relay                   bool
}

func (d Declarations) Resolve(relay bool) (Resolved, error) {
	for class := PathClass(0); class < pathClassCount; class++ {
		if _, ok := pathOutcomes[class]; !ok || ruleNames[class] == "" {
			return Resolved{}, fmt.Errorf("missing path-policy outcome for class %d", class)
		}
	}
	p := Resolved{Publication: d.PathPolicy, ExplicitPaths: d.ExplicitPaths, Writable: relay || d.RootWritable, relay: relay}
	if relay {
		// The metadata lane affects publication only, never local file permissions.
		if !d.RootWritable {
			p.Publication.Writable = append(slices.Clone(d.Writable), ".git")
		}
		p.local = d.cloneClassifier().effectiveRules(func(class PathClass) PathClass { return pathOutcomes[class].advisory })
		return p, nil
	}
	p.local = d.literalClassifier().effectiveRules(func(class PathClass) PathClass { return pathOutcomes[class].hostMount })
	for _, rule := range p.local {
		switch rule.Class {
		case Hidden:
			p.Hidden = append(p.Hidden, rule.Path)
			continue
		case ReadOnly:
			p.ReadOnly = append(p.ReadOnly, rule.Path)
		case Writable:
			p.Write = append(p.Write, rule.Path)
		default:
			return Resolved{}, fmt.Errorf("invalid resolved path policy")
		}
		p.Overlays = append(p.Overlays, rule)
	}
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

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

// Mount outcomes and publication classification share the same rules.
var mountOutcomes = map[PathClass][3]PathClass{
	//                         no relay, relay normal, relay maintenance
	Writable: {Writable, Writable, Writable},
	Review:   {ReadOnly, Writable, Writable},
	ReadOnly: {ReadOnly, ReadOnly, Writable},
	Hidden:   {Hidden, Hidden, Hidden},
}

var ruleNames = map[PathClass]string{
	Writable: "rw", Review: "review", ReadOnly: "ro", Hidden: "hidden",
}

// Resolved keeps the ordinary publication policy separate from runtime
// mount policy, which can differ in maintenance.
type Resolved struct {
	PublicationRootWritable bool
	MountRootWritable       bool
	Publication             []Rule
	Mounts                  []Rule
}

func Resolve(policy PathPolicy, relay bool, mode string) (Resolved, error) {
	var result Resolved
	for class := PathClass(0); class < pathClassCount; class++ {
		if _, ok := mountOutcomes[class]; !ok || ruleNames[class] == "" {
			return result, fmt.Errorf("missing path-policy outcome for class %d", class)
		}
	}
	column := 0
	if relay {
		column = 1
		// A clone has private Git metadata. An explicit restriction still
		// wins over this default writable lane.
		if !policy.RootWritable {
			policy.Writable = append(slices.Clone(policy.Writable), ".git")
		}
	}
	switch mode {
	case "normal":
	case "maintenance":
		if !relay {
			return result, fmt.Errorf("maintenance requires the Git relay")
		}
		column = 2
	default:
		return result, fmt.Errorf("unknown launch mode")
	}
	mount := func(class PathClass) PathClass { return mountOutcomes[class][column] }
	classifier := policy.Classifier()
	if relay && mount(classifier.classAt(".git/config")) != Writable {
		return result, fmt.Errorf("Git relay needs writable clone .git/config; remove its explicit protection or set GIT_RELAY=off")
	}
	return Resolved{
		PublicationRootWritable: policy.RootWritable,
		MountRootWritable:       mount(classifier.rootClass()) == Writable,
		Publication:             classifier.effectiveRules(func(class PathClass) PathClass { return class }),
		Mounts:                  classifier.effectiveRules(mount),
	}, nil
}

func WriteResolvedPolicy(input io.Reader, output io.Writer, relay bool, mode string) error {
	declarations, err := ReadPolicy(input)
	if err != nil {
		return err
	}
	resolved, err := Resolve(declarations.PathPolicy, relay, mode)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "root\t%t\nmount-root\t%t\n", resolved.PublicationRootWritable, resolved.MountRootWritable); err != nil {
		return err
	}
	for _, rule := range resolved.Publication {
		if _, err := fmt.Fprintf(output, "%s\t%s\n", ruleNames[rule.Class], rule.Path); err != nil {
			return err
		}
	}
	for _, rule := range resolved.Mounts {
		if _, err := fmt.Fprintf(output, "mount-%s\t%s\n", ruleNames[rule.Class], rule.Path); err != nil {
			return err
		}
	}
	return nil
}

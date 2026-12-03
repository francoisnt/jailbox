// Package pathpolicy resolves project mount and publication rules.
package pathpolicy

import (
	"slices"
	"strings"
)

// PathPolicy describes ordinary project policy independently of runtime mounts.
type PathPolicy struct {
	RootWritable bool
	ReadOnly     []string
	Writable     []string
	Review       []string
	Anchors      []string
	Hidden       []string
}

// PathClass order is the exact-path tie breaker and publication severity.
type PathClass int

const (
	Writable PathClass = iota
	Review
	ReadOnly
	Hidden
	pathClassCount
)

type Rule struct {
	Class PathClass
	Path  string
}

func atOrBelow(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

// Classifier prepares an immutable rule list for repeated path checks.
type Classifier struct {
	rootWritable bool
	rules        []Rule
	anchors      []string
}

func (policy Classifier) rootClass() PathClass {
	if policy.rootWritable {
		return Writable
	}
	return ReadOnly
}

func (policy PathPolicy) Classifier() Classifier {
	rules := make([]Rule, 0, len(policy.Writable)+len(policy.Review)+len(policy.ReadOnly)+len(policy.Hidden))
	for class, paths := range [...][]string{
		Writable: policy.Writable, Review: policy.Review, ReadOnly: policy.ReadOnly, Hidden: policy.Hidden,
	} {
		for _, path := range paths {
			rules = append(rules, Rule{PathClass(class), path})
		}
	}
	return Classifier{policy.RootWritable, rules, slices.Clone(policy.Anchors)}
}

// classAt resolves explicit rules by specificity, with hidden paths always
// winning. Automatic anchors never grant write access or lose review
// protection to an explicit writable declaration.
func (policy Classifier) classAt(path string) PathClass {
	class, specificity := policy.rootClass(), 0
	for _, rule := range policy.rules {
		if !atOrBelow(path, rule.Path) {
			continue
		}
		if rule.Class == Hidden {
			return Hidden
		}
		if n := len(rule.Path); n > specificity || n == specificity && rule.Class > class {
			class, specificity = rule.Class, n
		}
	}
	if class == Writable {
		for _, anchor := range policy.anchors {
			if atOrBelow(path, anchor) {
				return Review
			}
		}
	}
	return class
}

// Classify also covers removal/replacement of an ancestor of a protected
// pathname, irrespective of whether that pathname currently exists.
func (policy Classifier) Classify(path string) PathClass {
	class := policy.classAt(path)
	for _, rule := range policy.rules {
		if atOrBelow(rule.Path, path) {
			class = max(class, policy.classAt(rule.Path))
		}
	}
	for _, anchor := range policy.anchors {
		if atOrBelow(anchor, path) {
			class = max(class, policy.classAt(anchor))
		}
	}
	return class
}

func ValidPath(path string) bool {
	for _, component := range strings.Split(path, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	return true
}

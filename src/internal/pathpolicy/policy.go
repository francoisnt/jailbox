// Package pathpolicy resolves project mount and publication rules.
package pathpolicy

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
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

// CanonicalPath compares valid UTF-8 components by canonical caseless
// matching. Invalid components retain their original bytes. The normalizer
// can insert a combining grapheme joiner (CGJ) in long non-starter runs;
// conservatively reject any resulting CGJ rather than use an ambiguous key.
func CanonicalPath(path string) (string, bool) {
	parts := strings.Split(path, "/")
	fold := cases.Fold()
	for i, part := range parts {
		if utf8.ValidString(part) {
			decomposed := norm.NFD.String(part)
			key := norm.NFD.String(fold.String(decomposed))
			if strings.ContainsRune(decomposed, '\u034f') || strings.ContainsRune(key, '\u034f') {
				return "", false
			}
			parts[i] = key
		}
	}
	return strings.Join(parts, "/"), true
}

// Classifier prepares immutable literal and normalized rule lists.
type Classifier struct {
	rootWritable bool
	rules        []Rule
	anchors      []string
	normalized   *Classifier
	unverifiable bool
}

func (policy Classifier) rootClass() PathClass {
	if policy.rootWritable {
		return Writable
	}
	return ReadOnly
}

func (policy PathPolicy) literalClassifier() Classifier {
	rules := make([]Rule, 0, len(policy.Writable)+len(policy.Review)+len(policy.ReadOnly)+len(policy.Hidden))
	for class, paths := range [...][]string{
		Writable: policy.Writable, Review: policy.Review, ReadOnly: policy.ReadOnly, Hidden: policy.Hidden,
	} {
		for _, path := range paths {
			rules = append(rules, Rule{PathClass(class), path})
		}
	}
	return Classifier{rootWritable: policy.RootWritable, rules: rules, anchors: slices.Clone(policy.Anchors)}
}

// Identity covers only the path classification rules used by the relay.
// Ordering and duplicate declarations do not change those rules.
func (policy PathPolicy) Identity() string {
	classifier := policy.literalClassifier()
	slices.SortFunc(classifier.rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.Class, b.Class), strings.Compare(a.Path, b.Path))
	})
	slices.Sort(classifier.anchors)
	digest := sha256.New()
	fmt.Fprintf(digest, "path policy 1 %t\n", classifier.rootWritable)
	for _, rule := range slices.Compact(classifier.rules) {
		fmt.Fprintf(digest, "%d %x\n", rule.Class, rule.Path)
	}
	for _, anchor := range slices.Compact(classifier.anchors) {
		fmt.Fprintf(digest, "anchor %x\n", anchor)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func (policy PathPolicy) Classifier() Classifier {
	literal := policy.literalClassifier()
	normalized := Classifier{rootWritable: policy.RootWritable, rules: slices.Clone(literal.rules), anchors: slices.Clone(policy.Anchors)}
	for i := range normalized.rules {
		key, ok := CanonicalPath(normalized.rules[i].Path)
		if !ok {
			literal.unverifiable = true
			return literal
		}
		normalized.rules[i].Path = key
	}
	for i := range normalized.anchors {
		key, ok := CanonicalPath(normalized.anchors[i])
		if !ok {
			literal.unverifiable = true
			return literal
		}
		normalized.anchors[i] = key
	}
	literal.normalized = &normalized
	return literal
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
	if class == Writable && policy.hasAnchor(path, false) {
		return Review
	}
	return class
}

// Classify also covers removal/replacement of an ancestor of a protected
// pathname, irrespective of whether that pathname currently exists.
func (policy Classifier) Classify(path string) PathClass {
	key, ok := CanonicalPath(path)
	if policy.unverifiable || !ok {
		return Hidden
	}
	class := policy.classifyLiteral(path)
	if policy.normalized != nil {
		class = max(class, policy.normalized.classifyLiteral(key))
	}
	return class
}

func (policy Classifier) classifyLiteral(path string) PathClass {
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

// TouchesAnchor reports whether a path is at, under, or replaces an
// ancestor of a declared launch anchor. It uses the classifier's anchor
// lists independently of the effective publication class at that path.
func (policy Classifier) TouchesAnchor(path string) bool {
	if policy.hasAnchor(path, true) {
		return true
	}
	key, ok := CanonicalPath(path)
	return ok && policy.normalized != nil && policy.normalized.hasAnchor(key, true)
}

func (policy Classifier) hasAnchor(path string, includeDescendants bool) bool {
	return slices.ContainsFunc(policy.anchors, func(anchor string) bool {
		return atOrBelow(path, anchor) || includeDescendants && atOrBelow(anchor, path)
	})
}

package pathpolicy

import (
	"fmt"
	"os"
	"path"
	"slices"
	"strings"
	"testing"
)

func addTestPathRule(policy *PathPolicy, class PathClass, path string) {
	switch class {
	case Writable:
		policy.Writable = append(policy.Writable, path)
	case Review:
		policy.Review = append(policy.Review, path)
	case ReadOnly:
		policy.ReadOnly = append(policy.ReadOnly, path)
	}
}

func TestClassifierDefaults(t *testing.T) {
	if got := (Classifier{}).Classify("file"); got != ReadOnly {
		t.Fatalf("empty classifier has class %v, want read-only", got)
	}
}

func TestPublicationOutcomes(t *testing.T) {
	want := map[PathClass]PublicationOutcome{
		Writable: PublicationAllowed,
		Review:   PublicationNeedsApproval,
		ReadOnly: PublicationProhibited,
	}
	if len(want) != int(pathClassCount) || len(pathOutcomes) != len(want) {
		t.Fatal("publication outcomes do not cover all path classes")
	}
	for class, expected := range want {
		if got := class.Publication(); got != expected {
			t.Errorf("class %v: publication outcome %v, want %v", class, got, expected)
		}
	}
	if got := pathClassCount.Publication(); got != PublicationProhibited {
		t.Fatal("unknown class permitted publication")
	}
}

// Check declared names, ancestors and descendants, including clone metadata.
func assertPublication(t *testing.T, original, resolved PathPolicy) {
	t.Helper()
	if !original.RootWritable {
		original.Writable = append(slices.Clone(original.Writable), ".git")
	}
	want, got := original.Classifier(), resolved.Classifier()
	names := map[string]bool{"unrelated": true, ".git/config": true}
	for _, rule := range want.rules {
		names[rule.Path] = true
	}
	for _, anchor := range want.anchors {
		names[anchor] = true
	}
	for name := range names {
		for _, candidate := range []string{name, name + "/file", name + "-other"} {
			if got.Classify(candidate) != want.Classify(candidate) {
				t.Fatalf("publication for %q: %v != %v (input %+v, resolved %+v)", candidate, got.Classify(candidate), want.Classify(candidate), original, resolved)
			}
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if got.Classify(parent) != want.Classify(parent) {
				t.Fatalf("publication for ancestor %q: %v != %v (input %+v, resolved %+v)", parent, got.Classify(parent), want.Classify(parent), original, resolved)
			}
		}
	}
}

func assertGrid(t *testing.T, input string, root bool, effective []Rule) {
	t.Helper()
	policy, err := ReadPolicy(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	p, err := policy.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	assertPublication(t, policy.PathPolicy, p.Publication)
	readOnly := policy.AdvisoryReadOnly()
	if readOnly(".git/config") || readOnly("unrelated") == root {
		t.Fatalf("incorrect advisory .git exemption or default: %q", input)
	}
	for _, rule := range effective {
		class := rule.Class
		if got := readOnly(rule.Path + "/file"); got != (class == ReadOnly) {
			t.Fatalf("advisory access under %q = %t, want %v for %q", rule.Path, got, class, input)
		}
	}
}

func TestReviewPolicyGrid(t *testing.T) {
	classes := []PathClass{Writable, Review, ReadOnly}
	names := map[PathClass]string{Writable: "rw", Review: "review", ReadOnly: "ro"}
	for _, parent := range classes {
		for _, child := range classes {
			policy := PathPolicy{RootWritable: true}
			addTestPathRule(&policy, parent, "a")
			addTestPathRule(&policy, child, "a/b")
			want := child
			if got := policy.Classifier().classAt("a/b/file"); got != want {
				t.Fatalf("nested %v %v: got %v, want %v", parent, child, got, want)
			}
			policy = PathPolicy{RootWritable: true}
			addTestPathRule(&policy, parent, "a")
			addTestPathRule(&policy, child, "a")
			if got := policy.Classifier().classAt("a/file"); got != max(parent, child) {
				t.Fatalf("tie %v %v: got %v", parent, child, got)
			}
			for _, root := range []bool{false, true} {
				input := fmt.Sprintf("root\t%t\n%s\ta\n%s\ta/b\n", root, names[parent], names[child])
				assertGrid(t, input, root, []Rule{{parent, "a"}, {child, "a/b"}})
				input = fmt.Sprintf("root\t%t\n%s\ta\n%s\ta\n", root, names[parent], names[child])
				assertGrid(t, input, root, []Rule{{max(parent, child), "a"}})
			}
		}
	}
	for _, root := range []bool{false, true} {
		policy := PathPolicy{RootWritable: root, Anchors: []string{"a"}, Writable: []string{"a/b"}, ReadOnly: []string{"a/b/c"}}
		input := fmt.Sprintf("root\t%t\nanchor\ta\nrw\ta/b\nro\ta/b/c\n", root)
		parent := ReadOnly
		if root {
			parent = Review
		}
		rules := []Rule{{parent, "a"}, {Review, "a/b"}, {ReadOnly, "a/b/c"}}
		assertGrid(t, input, root, rules)
		if got := policy.Classifier().classAt("a/b/file"); got != Review {
			t.Fatalf("writable exception removed anchor: %v", got)
		}
		if got := policy.Classifier().classAt("a/b/c"); got != ReadOnly {
			t.Fatalf("anchor loosened read-only: %v", got)
		}
		if got := policy.Classifier().classAt("a"); got != map[bool]PathClass{true: Review, false: ReadOnly}[root] {
			t.Fatalf("anchor changed root access: %v", got)
		}
	}
}

// Documentation uses the same case grid as the resolver, including the
// independently resolved advisory and publication results. A changed declaration
// cannot silently leave the user-facing table describing the old behavior.
func TestDocumentedPathOutcomes(t *testing.T) {
	raw, err := os.ReadFile("../../docs/path-policy.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	labels := map[PathClass]string{Writable: "Writable", ReadOnly: "Read-only", Review: "Review required"}
	accessLabels := map[PathClass]string{Writable: "Read-write", ReadOnly: "Read-only"}
	classes := []PathClass{Writable, ReadOnly, Review}
	_, nested, ok := strings.Cut(doc, "### Nested declarations")
	if !ok {
		t.Fatal("missing nested declarations")
	}
	nested, overlap, ok := strings.Cut(nested, "### Overlapping declarations")
	if !ok {
		t.Fatal("missing overlapping declarations")
	}
	overlap, _, ok = strings.Cut(overlap, "## Clone permissions and publication")
	if !ok {
		t.Fatal("missing clone permissions section")
	}
	for i, parent := range classes {
		nestedCells, overlapCells := []string{labels[parent]}, []string{labels[parent]}
		for j, child := range classes {
			policy := PathPolicy{RootWritable: true}
			addTestPathRule(&policy, parent, "a")
			addTestPathRule(&policy, child, "a/b")
			nestedResult := labels[policy.Classifier().classAt("a/b/file")]
			nestedCells = append(nestedCells, nestedResult)
			if j < i {
				overlapCells = append(overlapCells, "—")
				continue
			}
			policy = PathPolicy{RootWritable: true}
			addTestPathRule(&policy, parent, "a")
			addTestPathRule(&policy, child, "a")
			overlapCells = append(overlapCells, labels[policy.Classifier().classAt("a/file")])
		}
		for _, grid := range []struct {
			section string
			cells   []string
		}{{nested, nestedCells}, {overlap, overlapCells}} {
			row := "| " + strings.Join(grid.cells, " | ") + " |"
			if !strings.Contains(grid.section, row+"\n") {
				t.Fatalf("missing documented precedence row: %s", row)
			}
		}
	}

	for _, class := range classes {
		outcomes := pathOutcomes[class]
		advisory := accessLabels[outcomes.advisory]
		if row := fmt.Sprintf("| %s | %s |", labels[class], advisory); !strings.Contains(doc, row+"\n") {
			t.Fatalf("missing documented path-policy row: %s", row)
		}
		publication := map[PublicationOutcome]string{
			PublicationProhibited: "Refused", PublicationAllowed: "Allowed", PublicationNeedsApproval: "Needs host approval",
		}[class.Publication()]
		row := fmt.Sprintf("| %s | %s | Refused | %s |", labels[class], publication, publication)
		if !strings.Contains(doc, row+"\n") {
			t.Fatalf("missing documented publication row: %s", row)
		}
	}
}

func TestCanonicalPublication(t *testing.T) {
	policy := PathPolicy{RootWritable: false, Writable: []string{"Open"}, ReadOnly: []string{"Open/Straße", "Open/Café"}, Review: []string{"Open/Review"}}
	for _, tc := range []struct {
		path string
		want PathClass
	}{
		{"Open/STRASSE/file", ReadOnly}, {"Open/CAFE\u0301", ReadOnly}, {"Open/REVIEW", Review},
		{"Open/plain", Writable}, {"OPEN/plain", ReadOnly}, {"Open", ReadOnly},
	} {
		if got := policy.Classifier().Classify(tc.path); got != tc.want {
			t.Errorf("%q: got %v want %v", tc.path, got, tc.want)
		}
	}
	policy = PathPolicy{RootWritable: true, ReadOnly: []string{"a/\xff"}}
	if got := policy.Classifier().Classify("A/\xff"); got != ReadOnly {
		t.Fatal("valid component was not folded")
	}
	if got := policy.Classifier().Classify("a/\xfe"); got != Writable {
		t.Fatal("invalid byte sequences conflated")
	}
}

func TestUnverifiableCanonicalPublication(t *testing.T) {
	// These names are canonically equivalent, but need to reorder the
	// lower-class dot below across more than 30 consecutive non-starters.
	acute := strings.Repeat("\u0301", 30)
	first, second := "a"+acute+"\u0323", "a\u0323"+acute
	if _, ok := CanonicalPath("a" + acute); !ok {
		t.Fatal("stream-safe sequence rejected")
	}
	for _, path := range []string{first, second, "a\u034f"} {
		if _, ok := CanonicalPath(path); ok {
			t.Fatalf("ambiguous normalized name accepted: %q", path)
		}
		if got := (PathPolicy{RootWritable: true}).Classifier().Classify(path); got != Uncomparable || got.Publication() != PublicationProhibited {
			t.Fatalf("unverifiable candidate did not refuse: %v", got)
		}
	}
	for _, policy := range []PathPolicy{
		{RootWritable: true, ReadOnly: []string{"parent/" + first}},
		{RootWritable: true, Anchors: []string{"parent/" + second}},
	} {
		classifier := policy.Classifier()
		for _, path := range []string{"parent/" + first, "parent/" + second, "parent", "ordinary"} {
			if got := classifier.Classify(path); got != Uncomparable || got.Publication() != PublicationProhibited {
				t.Fatalf("unverifiable declaration did not refuse %q: %v", path, got)
			}
		}
	}
}

func TestNormalizedPublicationKeepsLiteralDeclarations(t *testing.T) {
	d := Declarations{PathPolicy: PathPolicy{Writable: []string{"dir"}, ReadOnly: []string{"DIR/private"}}}
	p, err := d.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	resolved := p.Publication
	assertPublication(t, d.PathPolicy, resolved)
	if got := resolved.Classifier().Classify("dir/private/file"); got != ReadOnly {
		t.Fatalf("publication lost normalized restriction: %v", got)
	}
	if resolved.AdvisoryReadOnly()("dir/private/file") {
		t.Fatal("normalized restriction changed literal advisory access")
	}
}

func TestTouchesAnchorUsesDeclaredCanonicalPaths(t *testing.T) {
	classifier := (PathPolicy{
		Anchors:  []string{"Launch/Café"},
		ReadOnly: []string{"Launch"},
	}).Classifier()
	for path, want := range map[string]bool{
		"Launch":                true,
		"Launch/Café":           true,
		"LAUNCH/cafe\u0301/sub": true,
		"Launch/Café-other":     false,
		"jailbox.conf":          false,
	} {
		if got := classifier.TouchesAnchor(path); got != want {
			t.Errorf("TouchesAnchor(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestPublicationIdentityUsesClassificationRules(t *testing.T) {
	base := PathPolicy{RootWritable: true, Anchors: []string{"config"}, Review: []string{"a", "b", "a"}}
	same := PathPolicy{RootWritable: true, Anchors: []string{"config", "config"}, Review: []string{"b", "a"}}
	if base.Identity() != same.Identity() {
		t.Fatal("ordering or duplicate declarations changed policy identity")
	}
	for _, changed := range []PathPolicy{
		{Anchors: same.Anchors, Review: same.Review},
		{RootWritable: true, Anchors: same.Anchors, ReadOnly: same.Review},
		{RootWritable: true, Anchors: []string{"other"}, Review: same.Review},
	} {
		if changed.Identity() == base.Identity() {
			t.Errorf("changed rules kept identity: %+v", changed)
		}
	}
	if (PathPolicy{Review: []string{"\xff"}}).Identity() == (PathPolicy{Review: []string{"\xfe"}}).Identity() {
		t.Fatal("non-UTF-8 names collapsed in policy identity")
	}
}

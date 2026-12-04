package pathpolicy

import (
	"fmt"
	"os"
	"path"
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
	case Hidden:
		policy.Hidden = append(policy.Hidden, path)
	}
}

func TestClassifierDefaults(t *testing.T) {
	if got := (Classifier{}).Classify("file"); got != ReadOnly {
		t.Fatalf("empty classifier has class %v, want read-only", got)
	}
}

func TestPublicationOutcomes(t *testing.T) {
	want := map[PathClass]PublicationOutcome{
		Writable: {true, FetchAccepted},
		Review:   {false, FetchReviewRequired},
		ReadOnly: {false, FetchExcluded},
		Hidden:   {false, FetchExcluded},
	}
	if len(want) != int(pathClassCount) || len(pathOutcomes) != len(want) {
		t.Fatal("publication outcomes do not cover all path classes")
	}
	for class, expected := range want {
		if got := class.Publication(); got != expected {
			t.Errorf("class %v: publication outcome %v, want %v", class, got, expected)
		}
	}
	if got := pathClassCount.Publication(); got.DirectPushAllowed || got.ReviewFetch != FetchExcluded {
		t.Fatal("unknown class permitted publication")
	}
}

// Read the same serialized publication records that the relay consumes.
// Check declared names, their ancestors and ordinary descendants, including
// the implicit clone metadata lane when the root is restricted.
func assertPublicationRoundTrip(t *testing.T, input, output string, relay bool) {
	t.Helper()
	original, err := ReadPolicy(strings.NewReader(input))
	if err != nil {
		t.Fatal(err)
	}
	if relay && !original.RootWritable {
		original.Writable = append(original.Writable, ".git")
	}
	var records strings.Builder
	for _, line := range strings.Split(output, "\n") {
		if line != "" && !strings.HasPrefix(line, "mount-") {
			fmt.Fprintln(&records, line)
		}
	}
	resolved, err := ReadPolicy(strings.NewReader(records.String()))
	if err != nil {
		t.Fatal(err)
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
				t.Fatalf("publication round trip for %q: %v != %v (input %q, records %q)", candidate, got.Classify(candidate), want.Classify(candidate), input, records.String())
			}
		}
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if got.Classify(parent) != want.Classify(parent) {
				t.Fatalf("publication round trip for ancestor %q: %v != %v (input %q, records %q)", parent, got.Classify(parent), want.Classify(parent), input, records.String())
			}
		}
	}
}

// Check the exact mount boundaries for a chain of nested paths, using the
// expected effective classes from the precedence grid, not the resolver.
func assertGridMounts(t *testing.T, input string, root bool, effective, ordinary []Rule) {
	t.Helper()
	for column, mode := range []struct {
		relay bool
		name  string
	}{{false, "normal"}, {true, "normal"}, {true, "maintenance"}} {
		access := map[PathClass][3]string{
			Writable: {"rw", "rw", "rw"},
			Review:   {"ro", "rw", "rw"},
			ReadOnly: {"ro", "ro", "rw"},
			Hidden:   {"hidden", "", ""},
		}
		rootRW := root || mode.name == "maintenance"
		want := []string{fmt.Sprintf("mount-root\t%t", rootRW)}
		inherited := "ro"
		if rootRW {
			inherited = "rw"
		} else if mode.relay {
			want = append(want, "mount-rw\t.git")
		}
		boundaries := effective
		if mode.relay {
			boundaries = ordinary
		}
		for _, rule := range boundaries {
			outcome := access[rule.Class][column]
			if outcome != inherited {
				want = append(want, "mount-"+outcome+"\t"+rule.Path)
			}
			inherited = outcome
		}
		var out strings.Builder
		if err := WriteResolvedPolicy(strings.NewReader(input), &out, mode.relay, mode.name); err != nil {
			t.Fatal(err)
		}
		assertPublicationRoundTrip(t, input, out.String(), mode.relay)
		var got []string
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(line, "mount-") {
				got = append(got, line)
			}
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Fatalf("policy %q relay=%t mode=%s: got mounts %q, want %q", input, mode.relay, mode.name, got, want)
		}
	}
}

func TestReviewPolicyGrid(t *testing.T) {
	classes := []PathClass{Writable, Review, ReadOnly, Hidden}
	names := map[PathClass]string{Writable: "rw", Review: "review", ReadOnly: "ro", Hidden: "hidden"}
	for _, parent := range classes {
		for _, child := range classes {
			policy := PathPolicy{RootWritable: true}
			addTestPathRule(&policy, parent, "a")
			addTestPathRule(&policy, child, "a/b")
			want := child
			if parent == Hidden {
				want = Hidden
			}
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
				// Nested hidden declarations are rejected by the configuration layer.
				if parent != Hidden || child != Hidden {
					input := fmt.Sprintf("root\t%t\n%s\ta\n%s\ta/b\n", root, names[parent], names[child])
					ordinary := []Rule{}
					if parent != Hidden {
						ordinary = append(ordinary, Rule{parent, "a"})
					}
					if child != Hidden {
						ordinary = append(ordinary, Rule{child, "a/b"})
					}
					assertGridMounts(t, input, root, []Rule{{parent, "a"}, {want, "a/b"}}, ordinary)
				}
				input := fmt.Sprintf("root\t%t\n%s\ta\n%s\ta\n", root, names[parent], names[child])
				var ordinary []Rule
				if parent != Hidden || child != Hidden {
					class := parent
					if parent == Hidden {
						class = child
					} else if child != Hidden {
						class = max(parent, child)
					}
					ordinary = []Rule{{class, "a"}}
				}
				assertGridMounts(t, input, root, []Rule{{max(parent, child), "a"}}, ordinary)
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
		assertGridMounts(t, input, root, rules, rules)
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

func TestModeOutputs(t *testing.T) {
	input := "root\tfalse\nrw\tsrc\nro\tsrc/locked\nreview\tsrc/locked/edit\nanchor\tsrc/setup\nhidden\tsrc/secret\n"
	for _, tc := range []struct {
		relay     bool
		mode      string
		want, not string
	}{
		{false, "normal", "mount-ro\tsrc/setup", "mount-rw\tsrc/locked/edit"},
		{true, "normal", "mount-rw\tsrc/locked/edit", "mount-ro\tsrc/setup"},
		{true, "maintenance", "mount-root\ttrue", "mount-ro\t"},
	} {
		var out strings.Builder
		if err := WriteResolvedPolicy(strings.NewReader(input), &out, tc.relay, tc.mode); err != nil {
			t.Fatal(err)
		}
		assertPublicationRoundTrip(t, input, out.String(), tc.relay)
		if !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), tc.not) {
			t.Fatalf("%+v: %q", tc, out.String())
		}
		if !strings.Contains(out.String(), "anchor\tsrc/setup\n") || strings.Contains(out.String(), "mount-hidden\tsrc/secret\n") == tc.relay {
			t.Fatalf("missing publication or mask rule: %q", out.String())
		}
	}
	var out strings.Builder
	if err := WriteResolvedPolicy(strings.NewReader(input), &out, false, "maintenance"); err == nil {
		t.Fatal("maintenance without relay accepted")
	}
	out.Reset()
	if err := WriteResolvedPolicy(strings.NewReader("root\ttrue\nro\t.git/config\n"), &out, true, "maintenance"); err != nil {
		t.Fatalf("maintenance lifts read-only Git configuration: %v", err)
	}
	if !strings.Contains(out.String(), "ro\t.git/config\n") || strings.Contains(out.String(), "mount-ro\t.git/config") {
		t.Fatal("maintenance changed ordinary publication policy")
	}
}

// Documentation uses the same case grid as the resolver, including the
// independently resolved mount and publication results. A changed declaration
// cannot silently leave the user-facing table describing the old behavior.
func TestDocumentedPathOutcomes(t *testing.T) {
	raw, err := os.ReadFile("../../../../../docs/path-policy.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(raw)
	labels := map[PathClass]string{Writable: "Writable", ReadOnly: "Read-only", Review: "Review required", Hidden: "Hidden"}
	mountLabels := map[PathClass]string{Writable: "Read-write", ReadOnly: "Read-only", Hidden: "Masked", omitMountDeclaration: "Ordinary policy"}
	classes := []PathClass{Writable, ReadOnly, Review, Hidden}
	_, nested, ok := strings.Cut(doc, "### Nested declarations")
	if !ok {
		t.Fatal("missing nested declarations")
	}
	nested, overlap, ok := strings.Cut(nested, "### Overlapping declarations")
	if !ok {
		t.Fatal("missing overlapping declarations")
	}
	overlap, _, ok = strings.Cut(overlap, "## With the Git relay")
	if !ok {
		t.Fatal("missing relay section")
	}
	for i, parent := range classes {
		nestedCells, overlapCells := []string{labels[parent]}, []string{labels[parent]}
		for j, child := range classes {
			policy := PathPolicy{RootWritable: true}
			addTestPathRule(&policy, parent, "a")
			addTestPathRule(&policy, child, "a/b")
			nestedResult := labels[policy.Classifier().classAt("a/b/file")]
			if parent == Hidden && child == Hidden {
				nestedResult = "Invalid" // Disallowed by configuration validation.
			}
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
		outcomes := pathOutcomes[class].mount
		for _, row := range []string{
			fmt.Sprintf("| %s | %s | %s |", labels[class], mountLabels[outcomes[1]], mountLabels[outcomes[2]]),
			fmt.Sprintf("| %s | %s |", labels[class], mountLabels[outcomes[0]]),
		} {
			if !strings.Contains(doc, row+"\n") {
				t.Fatalf("missing documented path-policy row: %s", row)
			}
		}
		publication := class.Publication()
		push := "Refused"
		if publication.DirectPushAllowed {
			push = "Allowed"
		}
		fetch := map[FetchOutcome]string{
			FetchExcluded: "Excluded", FetchAccepted: "Accepted", FetchReviewRequired: "Accepted with review report",
		}[publication.ReviewFetch]
		row := fmt.Sprintf("| %s | %s | Refused | %s |", labels[class], push, fetch)
		if !strings.Contains(doc, row+"\n") {
			t.Fatalf("missing documented publication row: %s", row)
		}
	}
}

func TestCanonicalPublication(t *testing.T) {
	policy := PathPolicy{RootWritable: false, Writable: []string{"Open"}, Hidden: []string{"Open/Straße"}, ReadOnly: []string{"Open/Café"}, Review: []string{"Open/Review"}}
	for _, tc := range []struct {
		path string
		want PathClass
	}{
		{"Open/STRASSE/file", Hidden}, {"Open/CAFE\u0301", ReadOnly}, {"Open/REVIEW", Review},
		{"Open/plain", Writable}, {"OPEN/plain", ReadOnly}, {"Open", Hidden},
	} {
		if got := policy.Classifier().Classify(tc.path); got != tc.want {
			t.Errorf("%q: got %v want %v", tc.path, got, tc.want)
		}
	}
	policy = PathPolicy{RootWritable: true, Hidden: []string{"a/\xff"}}
	if got := policy.Classifier().Classify("A/\xff"); got != Hidden {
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
		if got := (PathPolicy{RootWritable: true}).Classifier().Classify(path); got != Hidden {
			t.Fatalf("unverifiable candidate did not refuse: %v", got)
		}
	}
	for _, policy := range []PathPolicy{
		{RootWritable: true, ReadOnly: []string{"parent/" + first}},
		{RootWritable: true, Anchors: []string{"parent/" + second}},
	} {
		classifier := policy.Classifier()
		for _, path := range []string{"parent/" + first, "parent/" + second, "parent", "ordinary"} {
			if got := classifier.Classify(path); got != Hidden {
				t.Fatalf("unverifiable declaration did not refuse %q: %v", path, got)
			}
		}
	}
}

func TestNormalizedPublicationRecordsKeepLiteralDeclarations(t *testing.T) {
	input := "root\tfalse\nrw\tdir\nro\tDIR/private\n"
	for _, mode := range []string{"normal", "maintenance"} {
		var out strings.Builder
		if err := WriteResolvedPolicy(strings.NewReader(input), &out, true, mode); err != nil {
			t.Fatal(err)
		}
		var publication strings.Builder
		for _, line := range strings.Split(out.String(), "\n") {
			if line != "" && !strings.HasPrefix(line, "mount-") {
				fmt.Fprintln(&publication, line)
			}
		}
		resolved, err := ReadPolicy(strings.NewReader(publication.String()))
		if err != nil {
			t.Fatal(err)
		}
		if got := resolved.Classifier().Classify("dir/private/file"); got != ReadOnly {
			t.Fatalf("%s: publication lost normalized restriction: %v", mode, got)
		}
	}
}

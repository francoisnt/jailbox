package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The compiler already rejects imports of core's internal packages. Look for
// the names needed to run the engine or find core state and sources instead.
var privateCore = regexp.MustCompile(
	`(^|/)podman(\s|$)|(^|/)(projects|portals|ssh-generation|git-relay)(/|$)|(^|/)cmd/jailcore(/|$)`)

// Reading string literals from the syntax tree ignores comments and also finds
// names stored in variables or passed as separate path components.
func privateReferences(path string, source any) ([]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), path, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(node ast.Node) bool {
		if literal, ok := node.(*ast.BasicLit); ok && literal.Kind == token.STRING {
			value, unquoteErr := strconv.Unquote(literal.Value)
			if unquoteErr != nil {
				err = unquoteErr
			} else if privateCore.MatchString(value) {
				found = append(found, value)
			}
		}
		return true
	})
	return found, err
}

func TestFrontendUsesOnlyPublicCore(t *testing.T) {
	checked := 0
	// Parse every platform's files, including those this build excludes.
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		checked++
		found, err := privateReferences(path, nil)
		for _, value := range found {
			t.Errorf("%s: private core reference: %q", path, value)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no frontend sources found")
	}
}

func TestPrivateCoreReferencesAreDetected(t *testing.T) {
	for _, test := range []struct {
		body    string
		private bool
	}{
		{`exec.Command("podman", "ps")`, true},
		{"exec.Command(`podman`)", true},
		{`engine := "/usr/bin/podman"; exec.Command(engine)`, true},
		{`exec.Command("sh", "-c", "podman ps")`, true},
		{`os.Stat("jailbox/projects/id")`, true},
		{`filepath.Join(state, "jailbox", "portals", name)`, true},
		{`filepath.Join(state, "jailbox", "projects", id)`, true},
		{`os.ReadFile(state + "/ssh-generation/ssh_config")`, true},
		{`filepath.Join(state, "git-relay")`, true},
		{`os.ReadFile("cmd/jailcore/state")`, true},
		{`fmt.Println("Install the command podman before launching")`, false},
		{`filepath.Join(state, "jailbox", "editor-profiles", id)`, false},
		{`run() // podman ps in jailbox/projects/id`, false},
	} {
		found, err := privateReferences("example.go", "package main\nfunc example() {\n"+test.body+"\n}\n")
		if err != nil {
			t.Fatal(err)
		}
		if (len(found) != 0) != test.private {
			t.Errorf("%s: found %q, want private %v", test.body, found, test.private)
		}
	}
}

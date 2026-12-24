package pathpolicy

import (
	"strings"
	"testing"
)

func TestLaunchRules(t *testing.T) {
	policy := PathPolicy{
		Writable: []string{"src"}, ReadOnly: []string{"src/private"},
		Review: []string{"src/private/edit"}, Anchors: []string{"src/config"}, Hidden: []string{"src/secret"},
	}
	digest := strings.Repeat("d", 64)
	for _, mode := range []string{"off", "hold", "direct"} {
		t.Run(mode, func(t *testing.T) {
			var out strings.Builder
			commit := strings.Repeat("c", 40)
			if mode == "off" {
				commit = ""
			}
			p, err := (Declarations{PathPolicy: policy}).Resolve(mode != "off")
			if err != nil {
				t.Fatal(err)
			}
			if err := p.WriteRulesFile(&out, mode, digest, commit); err != nil {
				t.Fatal(err)
			}
			body := out.String()
			if !strings.HasPrefix(body, "Jailbox project path policy\n\nAgents: Do not edit protected files") ||
				!strings.Contains(body, "Configuration digest: "+digest) ||
				!strings.Contains(body, "Git relay: "+mode) || !strings.Contains(body, "anchor\tsrc/config\n") {
				t.Fatalf("rules file lost its instruction, metadata or anchors: %s", body)
			}
			parsed, relay, err := ReadRulesFile(strings.NewReader(body))
			if err != nil || relay != (mode != "off") {
				t.Fatalf("read rules file in %s: relay=%t, %v", mode, relay, err)
			}
			if relay {
				readOnly := parsed.AdvisoryReadOnly()
				if !readOnly("src/private/x") || readOnly("src/private/edit/x") || readOnly("src/secret/x") ||
					!strings.Contains(body, "Host commit: "+commit) {
					t.Fatalf("advisory rules or launch commit missing: %s", body)
				}
				push := "refused"
				if mode == "direct" {
					push = "allowed"
				}
				review := "refused"
				if mode == "direct" {
					review = "needs host approval"
				}
				if !strings.Contains(body, "rw\t"+push+"\tallowed\n") ||
					!strings.Contains(body, "review\t"+review+"\tneeds host approval\n") ||
					!strings.Contains(body, "ro\trefused\trefused\n") || !strings.Contains(body, "hidden\trefused\trefused\n") {
					t.Fatalf("wrong publication outcome: %s", body)
				}
			} else if !strings.Contains(body, "hidden\tsrc/secret\n") ||
				!strings.Contains(body, "Host commit: not recorded") {
				t.Fatalf("relay-off mask or commit status missing: %s", body)
			}
		})
	}
}

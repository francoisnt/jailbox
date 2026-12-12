package gitrelay

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

func TestLongCheckRefusalKeepsRulesReference(t *testing.T) {
	refused := HistoryResult{{
		Commit: strings.Repeat("a", 40),
		Violations: []Violation{{
			Path: strings.Repeat("界", 80) + "/" + strings.Repeat("界", 80),
		}},
	}}
	reason := protocolMessage(forwardproto.CheckRefusal + protectionReason(refused))
	if !strings.HasPrefix(reason, forwardproto.CheckRefusal) ||
		!strings.HasSuffix(reason, protectionRulesReference) ||
		!strings.Contains(reason, "...") || len(reason) > 400 || !utf8.ValidString(reason) {
		t.Fatalf("refusal lost its prefix or rules reference, or exceeded the wire limit: %q", reason)
	}
	if !strings.Contains(reason, pathpolicy.RulesFile) {
		t.Fatalf("missing rules file in %q", reason)
	}
}

package gitrelay

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestApprovalRecordSizeLimit(t *testing.T) {
	state := StateLayout{root: t.TempDir()}
	id := strings.Repeat("a", 64)
	comparison := reviewComparison{Commit: id, Parent: strings.Repeat("b", len(id))}
	record := reviewApproval{
		reviewSelection: reviewSelection{Policy: strings.Repeat("c", 64), Comparisons: []reviewComparison{comparison}},
		Branch:          []byte("work"),
		Candidate:       id,
		Token:           "1-" + id,
	}
	if err := state.saveApproval(record); err != nil {
		t.Fatal(err)
	}

	oversized := record
	oversized.Comparisons = slices.Repeat(record.Comparisons, maxApprovalRecordBytes/(2*len(id))+1)
	if err := state.saveApproval(oversized); err == nil {
		t.Fatal("the store accepted a record it cannot read")
	}
	if !state.hasApproval(ReviewRequest{Branch: "work", Candidate: id, Token: record.Token}) {
		t.Fatal("the failed write replaced the existing approval")
	}

	// Pad valid JSON with whitespace so only the size can make the
	// record unreadable. Check the boundary and its effect on publication.
	path := filepath.Join(state.approvalsPath(), record.Token)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, bytes.Repeat([]byte{' '}, maxApprovalRecordBytes-len(data)+1)...)
	if err := os.WriteFile(path, data[:maxApprovalRecordBytes], 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := state.approvals(len(id))[record.Policy][comparison]; !ok {
		t.Fatal("a record at the byte limit did not grant approval")
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := state.approvals(len(id))[record.Policy][comparison]; ok || state.hasApproval(ReviewRequest{Branch: "work", Candidate: id, Token: record.Token}) {
		t.Fatal("an oversized record granted approval")
	}
}

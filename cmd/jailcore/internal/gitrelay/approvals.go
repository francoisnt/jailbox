package gitrelay

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
)

const maxApprovalRecordBytes = 8 << 20

type reviewComparison struct {
	Commit string
	Parent string // Empty for a root commit.
}

type reviewSelection struct {
	Policy      string
	Comparisons []reviewComparison
}

type reviewApproval struct {
	reviewSelection
	Branch    []byte
	Candidate string
	Token     string
}

type approvedComparisons map[reviewComparison]struct{}

type approvalIndex map[string]approvedComparisons

func (review reviewSelection) valid(idLength int) bool {
	if len(review.Policy) != sha256.Size*2 || !validObjectID(review.Policy) || review.Comparisons == nil {
		return false
	}
	for _, comparison := range review.Comparisons {
		if len(comparison.Commit) != idLength || !validObjectID(comparison.Commit) ||
			(comparison.Parent != "" && (len(comparison.Parent) != idLength || !validObjectID(comparison.Parent))) {
			return false
		}
	}
	return true
}

func (state StateLayout) approvalsPath() string {
	return filepath.Join(state.root, "approvals")
}

func readApproval(directory, token string, idLength int) (reviewApproval, bool) {
	var record reviewApproval
	if _, _, ok := parseReviewToken(token, idLength); !ok {
		return record, false
	}
	data, err := privatefile.Read(filepath.Join(directory, token), maxApprovalRecordBytes)
	if err != nil || json.Unmarshal(data, &record) != nil {
		return record, false
	}
	return record, record.Token == token && len(record.Branch) != 0 &&
		len(record.Candidate) == idLength && validObjectID(record.Candidate) && record.reviewSelection.valid(idLength)
}

func (state StateLayout) hasApproval(request ReviewRequest) bool {
	directory, err := OpenStateLayout(state.approvalsPath())
	if err != nil {
		return false
	}
	record, ok := readApproval(directory.root, request.Token, len(request.Candidate))
	return ok && string(record.Branch) == request.Branch && record.Candidate == request.Candidate
}

func (state StateLayout) approvals(idLength int) approvalIndex {
	directory, err := OpenStateLayout(state.approvalsPath())
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(directory.root)
	if err != nil {
		return nil
	}
	approved := make(approvalIndex)
	for _, entry := range entries {
		record, ok := readApproval(directory.root, entry.Name(), idLength)
		if !ok || len(record.Comparisons) == 0 {
			continue
		}
		comparisons := approved[record.Policy]
		if comparisons == nil {
			comparisons = make(approvedComparisons)
			approved[record.Policy] = comparisons
		}
		for _, comparison := range record.Comparisons {
			comparisons[comparison] = struct{}{}
		}
	}
	return approved
}

func (state StateLayout) saveApproval(record reviewApproval) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if len(data) > maxApprovalRecordBytes {
		return fmt.Errorf("the approval record exceeds %d MiB", maxApprovalRecordBytes>>20)
	}
	path := state.approvalsPath()
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	directory, err := OpenStateLayout(path)
	if err != nil {
		return err
	}
	return privatefile.Write(directory.root, record.Token, data, 0600)
}

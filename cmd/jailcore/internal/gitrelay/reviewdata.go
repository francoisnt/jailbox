package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func reviewChanges(ctx context.Context, git, repository string, pair reviewComparison) ([]reviewprotocol.Change, error) {
	args := pair.commitDiffArgs("--raw", "--no-abbrev")
	cmd := gitCommand(ctx, git, repository, "", append([]string{"--no-replace-objects"}, args...)...)
	output, err := inspectGitOutput(ctx, cmd, "", "diff-tree")
	if err != nil {
		return nil, err
	}
	records := bytes.Split(output, []byte{0})
	if len(records)%2 != 1 || len(records[len(records)-1]) != 0 {
		return nil, errors.New("invalid Git review paths")
	}
	changes := make([]reviewprotocol.Change, 0, len(records)/2)
	for i := 0; i+1 < len(records); i += 2 {
		fields := strings.Fields(string(records[i]))
		path := records[i+1]
		if len(fields) != 5 || !strings.HasPrefix(fields[0], ":") ||
			!validObjectID(fields[2]) || !validObjectID(fields[3]) || !pathpolicy.ValidPath(string(path)) {
			return nil, errors.New("invalid Git review change")
		}
		changes = append(changes, reviewprotocol.Change{
			File:   reviewprotocol.File{Path: path, Status: fields[4]},
			Before: reviewprotocol.Object{Mode: fields[0][1:], ID: fields[2]},
			After:  reviewprotocol.Object{Mode: fields[1], ID: fields[3]},
		})
	}
	return changes, nil
}

func describeReview(ctx context.Context, git, repository string, policy pathpolicy.PathPolicy, history HistoryResult, prepared *reviewprotocol.Prepared) error {
	classifier := policy.Classifier()
	prepared.Commits = make([]reviewprotocol.Commit, 0, len(history))
	prepared.Files = []reviewprotocol.File{}
	files := make(map[string]string)
	for _, comparison := range history {
		changes, err := reviewChanges(ctx, git, repository, reviewComparison{Commit: comparison.Commit, Parent: comparison.Parent})
		if err != nil {
			return err
		}
		requiresReview := make(map[string]bool)
		for _, finding := range comparison.Violations {
			requiresReview[finding.Path] = true
		}
		for i := range changes {
			change := &changes[i]
			change.Review = requiresReview[string(change.Path)]
			path := string(change.Path)
			files[path] = "touched"
			prepared.LaunchInputs = prepared.LaunchInputs || classifier.TouchesAnchor(path)
		}
		prepared.Commits = append(prepared.Commits, reviewprotocol.Commit{ID: comparison.Commit, Parent: comparison.Parent, Changes: changes})
	}
	for _, path := range sortedRefs(files) {
		prepared.Files = append(prepared.Files, reviewprotocol.File{Path: []byte(path), Status: files[path]})
	}
	// Present predecessors first, including changes reverted in later commits.
	slices.Reverse(prepared.Commits)
	return readReviewBlobs(ctx, git, repository, prepared)
}

const reviewBlobLimit = 16 << 20

type reviewBlob struct {
	id       string
	size     int64
	required bool
}

// Read object sizes first so ordinary changes over the byte budget never
// need to be decompressed or sent to the frontend. A shared blob is charged
// once, with required content taking priority across the entire history.
func readReviewBlobs(ctx context.Context, git, repository string, prepared *reviewprotocol.Prepared) error {
	prepared.Blobs = make(map[string][]byte)
	prepared.OmittedBlobs = make(map[string]int64)
	required := make(map[string]bool)
	var ids []string
	for _, commit := range prepared.Commits {
		for _, change := range commit.Changes {
			for _, object := range []reviewprotocol.Object{change.Before, change.After} {
				switch object.Mode {
				case "000000", "160000": // absent path or submodule commit ID
					continue
				case "100644", "100755", "120000":
					if _, exists := required[object.ID]; !exists {
						ids = append(ids, object.ID)
					}
					required[object.ID] = required[object.ID] || change.Review
				default:
					return errors.New("invalid Git review file mode")
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sizes, err := localGit(ctx, git, repository, strings.Join(ids, "\n")+"\n", "cat-file", "--batch-check")
	if err != nil {
		return err
	}
	batch := make([]reviewBlob, 0, len(ids))
	remaining := int64(reviewBlobLimit)
	for _, id := range ids {
		line, rest, ok := bytes.Cut(sizes, []byte{'\n'})
		size, err := reviewBlobSize(line, id)
		if !ok || err != nil {
			return fmt.Errorf("could not inspect checked Git blob %s", id)
		}
		sizes = rest
		blob := reviewBlob{id, size, required[id]}
		// After overflow we still need all sizes to identify the largest change.
		if blob.required && remaining >= 0 {
			remaining -= blob.size
		}
		batch = append(batch, blob)
	}
	if len(sizes) != 0 {
		return errors.New("unexpected Git review blob sizes")
	}

	if remaining < 0 {
		return reviewDisplayError(prepared, batch)
	}
	included := batch[:0]
	var wants strings.Builder
	for _, blob := range batch {
		if !blob.required {
			if blob.size > remaining {
				prepared.OmittedBlobs[blob.id] = blob.size
				continue
			}
			remaining -= blob.size
		}
		included = append(included, blob)
		wants.WriteString(blob.id + "\n")
	}
	if len(included) == 0 {
		return nil
	}
	// Include room for each validated batch header and trailing line feed.
	outputLimit := reviewBlobLimit - int(remaining) + 96*len(included)
	bounded := context.WithValue(ctx, checkInspectionKey{}, &inspectionBudget{outputLeft: outputLimit})
	data, err := localGit(bounded, git, repository, wants.String(), "cat-file", "--batch")
	if err != nil {
		return err
	}
	for _, blob := range included {
		line, rest, ok := bytes.Cut(data, []byte{'\n'})
		size, err := reviewBlobSize(line, blob.id)
		if !ok || err != nil || size != blob.size || int64(len(rest)) <= size || rest[size] != '\n' {
			return fmt.Errorf("could not read checked Git blob %s", blob.id)
		}
		prepared.Blobs[blob.id] = rest[:size]
		data = rest[size+1:]
	}
	if len(data) != 0 {
		return errors.New("unexpected Git review blob contents")
	}
	return nil
}

func reviewDisplayError(prepared *reviewprotocol.Prepared, batch []reviewBlob) error {
	sizes := make(map[string]uint64)
	for _, blob := range batch {
		if blob.required {
			sizes[blob.id] = uint64(blob.size)
		}
	}
	var largest uint64
	var path []byte
	for _, commit := range prepared.Commits {
		for _, change := range commit.Changes {
			if !change.Review {
				continue
			}
			size := sizes[change.Before.ID]
			if change.After.ID != change.Before.ID {
				size += sizes[change.After.ID]
			}
			if size > largest {
				largest, path = size, change.Path
			}
		}
	}
	return fmt.Errorf("review-required contents exceed the %d MiB display limit. Largest required change: %+q (%d bytes before and after combined, counting identical contents once). Review earlier commits first or make the change on the host", reviewBlobLimit>>20, path, largest)
}

func reviewBlobSize(line []byte, id string) (int64, error) {
	fields := bytes.Fields(line)
	if len(fields) != 3 || string(fields[0]) != id || string(fields[1]) != "blob" {
		return 0, errors.New("invalid Git review blob")
	}
	size, err := strconv.ParseInt(string(fields[2]), 10, 64)
	if err != nil || size < 0 {
		return 0, errors.New("invalid Git review blob size")
	}
	return size, nil
}

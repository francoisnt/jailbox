package gitrelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/diagnostic"
	"github.com/francoisnt/jailbox/internal/gitendpoint"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

const (
	retainedRefPrefix = "refs/jailbox/reviews/"
	reviewLifetime    = 7 * 24 * time.Hour
)

type retainedReview struct {
	reviewSelection
	Branch []byte
}

func (state StateLayout) retainedReviews() string {
	return filepath.Join(state.root, string(RetainedCache))
}

// Keep retention out of incoming and served storage. Neither the review
// remote nor the check remote can advertise these refs, and recovery of
// either review cache cannot discard a pending approval.
func (state StateLayout) pruneReviews(ctx context.Context, m LaunchManifest, now time.Time, diagnostics io.Writer) error {
	repository := state.retainedReviews()
	git := string(m.Git)
	replace, err := needsRepository(ctx, git, repository)
	if err != nil {
		return err
	}
	if replace {
		if _, err := os.Lstat(repository); os.IsNotExist(err) {
			return CreateBareRepository(ctx, git, m.checkout(), repository, "")
		}
		if err := state.ReplaceDamagedCache(ctx, git, m.checkout(), RetainedCache, ""); err != nil {
			return err
		}
		fmt.Fprintln(diagnostics, "jailbox: replaced damaged retained review storage; pending approvals were discarded.")
		return nil
	}
	cmd := gitCommand(ctx, git, repository, "", "--no-replace-objects", "--git-dir="+repository,
		"for-each-ref", "--format=%(objectname) %(refname)", retainedRefPrefix)
	var warnings diagnostic.Tail
	cmd.Stderr = &warnings
	output, err := cmd.Output()
	if err != nil {
		return cacheInspectionError{repository, errors.New("could not read retained review references")}
	}
	// Git skips individual broken refs. Only listed, validated and expired
	// refs can be removed, so a successful partial listing is sufficient.
	if len(warnings) != 0 {
		fmt.Fprintln(diagnostics, "jailbox: ignored unreadable retained review references.")
	}
	var deletions strings.Builder
	for line := range strings.Lines(string(output)) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			fmt.Fprintln(diagnostics, "jailbox: ignored a malformed retained review reference.")
			continue
		}
		token, ok := strings.CutPrefix(fields[1], retainedRefPrefix)
		timestamp, tag, valid := parseReviewToken(token, len(m.Commit))
		if !ok || !valid || tag != fields[0] {
			fmt.Fprintln(diagnostics, "jailbox: ignored a malformed retained review reference.")
			continue
		}
		if now.Sub(timestamp) > reviewLifetime {
			fmt.Fprintf(&deletions, "delete %s %s\n", fields[1], fields[0])
		}
	}
	if deletions.Len() != 0 {
		_, err = writeLocalGit(ctx, git, repository, deletions.String(), "update-ref", "--stdin")
	}
	return err
}

func (r repositoryCopy) copyReviewObjects(ctx context.Context, candidate string) error {
	fetch := gitCommand(ctx, r.git, r.destination, "file")
	alias, env, err := gitendpoint.Pin(fetch.Env, r.source)
	if err != nil {
		return err
	}
	fetch = gitCommand(ctx, r.git, r.destination, "file", "--no-replace-objects", "fetch", "--no-tags",
		"--no-auto-gc", "--no-write-fetch-head", "--no-recurse-submodules", "--refmap=", "--", alias, candidate)
	fetch.Env = env
	fetchErr := fetch.runWrite()
	if fetchErr == nil && reviewObjectsReadable(ctx, r.git, r.destination, candidate) {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	// A damaged unrelated retention ref can prevent fetch negotiation.
	// Copy the exact object's graph without consulting any other ref.
	pack := gitCommand(ctx, r.git, r.source, "", "--no-replace-objects", "pack-objects", "--stdout", "--revs")
	pack.Stdin = strings.NewReader(candidate + "\n")
	index := gitCommand(ctx, r.git, r.destination, "", "index-pack", "--stdin")
	reader, writer := io.Pipe()
	pack.Stdout, index.Stdin = writer, reader
	packed := make(chan error, 1)
	go func() {
		err := pack.Run()
		writer.CloseWithError(err)
		packed <- err
	}()
	indexErr := index.runWrite()
	reader.CloseWithError(indexErr)
	packErr := <-packed
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if indexErr != nil || packErr != nil || !reviewObjectsReadable(ctx, r.git, r.destination, candidate) {
		return writeFailure("could not copy the checked Git review objects", errors.Join(fetchErr, indexErr, packErr))
	}
	return nil
}

func reviewObjectsReadable(ctx context.Context, git, repository, candidate string) bool {
	return gitCommand(ctx, git, repository, "", "--no-replace-objects", "rev-list", "--objects",
		"--no-object-names", "--missing=error", candidate, "--").Run() == nil
}

// Verify only the candidate's graph, including blob contents. An unrelated
// damaged retention ref must not block approval of a readable review.
func verifyRetainedObjects(ctx context.Context, git, repository, candidate string) error {
	ids, err := localGit(ctx, git, repository, "", "rev-list", "--objects", "--no-object-names", "--missing=error", candidate, "--")
	if err != nil {
		return err
	}
	cmd := gitCommand(ctx, git, repository, "", "--no-replace-objects", "cat-file", "--batch")
	reader, writer := io.Pipe()
	defer reader.Close()
	cmd.Stdin, cmd.Stdout = bytes.NewReader(ids), writer
	done := make(chan error, 1)
	go func() {
		err := cmd.Run()
		writer.CloseWithError(err)
		done <- err
	}()
	err = checkRetainedObjectStream(bufio.NewReader(reader), ids, len(candidate))
	reader.CloseWithError(err)
	return errors.Join(err, <-done)
}

func checkRetainedObjectStream(objects *bufio.Reader, ids []byte, idLength int) error {
	invalid := errors.New("unreadable or damaged retained Git object")
	for id := range bytes.SplitSeq(bytes.TrimSuffix(ids, []byte{'\n'}), []byte{'\n'}) {
		header, err := objects.ReadString('\n')
		fields := strings.Fields(header)
		if err != nil || len(fields) != 3 || fields[0] != string(id) {
			return invalid
		}
		size, err := strconv.ParseInt(fields[2], 10, 64)
		if err != nil || size < 0 {
			return invalid
		}
		digest := sha1.New()
		if idLength == 64 {
			digest = sha256.New()
		}
		fmt.Fprintf(digest, "%s %s\x00", fields[1], fields[2])
		if _, err := io.CopyN(digest, objects, size); err != nil || hex.EncodeToString(digest.Sum(nil)) != fields[0] {
			return invalid
		}
		if end, err := objects.ReadByte(); err != nil || end != '\n' {
			return invalid
		}
	}
	if _, err := objects.ReadByte(); err != io.EOF {
		return invalid
	}
	return nil
}

// The tag points to the candidate, keeping its objects reachable. Its
// message records the approval inputs and its timestamp gives the expiry.
func saveReview(ctx context.Context, git, repository string, p reviewprotocol.Prepared, selection reviewSelection, now time.Time) (string, error) {
	data, err := json.Marshal(retainedReview{reviewSelection: selection, Branch: p.Branch})
	if err != nil {
		return "", err
	}
	tag := fmt.Sprintf("object %s\ntype commit\ntag jailbox-review\ntagger jailbox <review@localhost> %d +0000\n\n%s\n",
		p.Candidate, now.Unix(), data)
	out, err := writeLocalGit(ctx, git, repository, tag, "mktag")
	if err != nil {
		return "", err
	}
	id := strings.TrimSuffix(string(out), "\n")
	if !validObjectID(id) || len(id) != len(p.Candidate) {
		return "", errors.New("could not record the checked Git review")
	}
	token := strconv.FormatInt(now.UnixNano(), 10) + "-" + id
	if _, err := writeLocalGit(ctx, git, repository, "", "update-ref", retainedRefPrefix+token, id); err != nil {
		return "", err
	}
	return token, nil
}

func parseReviewToken(token string, idLength int) (time.Time, string, bool) {
	stamp, id, ok := strings.Cut(token, "-")
	nanos, err := strconv.ParseInt(stamp, 10, 64)
	return time.Unix(0, nanos), id, ok && err == nil && nanos > 0 &&
		strconv.FormatInt(nanos, 10) == stamp && len(id) == idLength && validObjectID(id)
}

func loadReview(ctx context.Context, git, repository string, request ReviewRequest) (retainedReview, error) {
	var retained retainedReview
	_, tag, valid := parseReviewToken(request.Token, len(request.Candidate))
	if !valid {
		return retained, errors.New("the review token is invalid")
	}
	ref := retainedRefPrefix + request.Token
	out, err := localGit(ctx, git, repository, "", "rev-parse", "--verify", ref)
	if err != nil || string(out) != tag+"\n" {
		return retained, errors.New("the reviewed candidate or its token is unavailable")
	}
	out, err = localGit(ctx, git, repository, "", "cat-file", "tag", tag)
	if err != nil {
		return retained, errors.New("the reviewed candidate or its record is damaged")
	}
	hash, err := localGit(ctx, git, repository, string(out), "hash-object", "-t", "tag", "--stdin")
	header, data, ok := strings.Cut(string(out), "\n\n")
	if err != nil || string(hash) != tag+"\n" || !ok || !strings.HasPrefix(header, "object "+request.Candidate+"\ntype commit\n") ||
		json.Unmarshal([]byte(data), &retained) != nil || string(retained.Branch) != request.Branch || !retained.reviewSelection.valid(len(request.Candidate)) {
		return retained, errors.New("the reviewed candidate does not match the approval or its record is damaged")
	}
	return retained, nil
}

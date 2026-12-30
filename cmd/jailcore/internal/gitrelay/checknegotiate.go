package gitrelay

import (
	"context"
	"errors"
	"io"
	"strings"
)

func gitObjectFormat(idLength int) string {
	if idLength == 64 {
		return "sha256"
	}
	return "sha1"
}

// Serve only the v2 commands used by an empty fetch and by
// fetch --negotiate-only (including push.negotiate). No code path can serve
// a pack or read the host repository.
func negotiateCheck(ctx context.Context, git, incoming string, idLength int, mirrors []mirrorObjects, input io.Reader, output io.Writer) error {
	for _, capability := range []string{"version 2", "ls-refs", "fetch=wait-for-done", "object-format=" + gitObjectFormat(idLength)} {
		if err := writePacket(output, capability); err != nil {
			return err
		}
	}
	if err := writeFlush(output); err != nil {
		return err
	}
	reader := pktReader{input}
	for remaining := 16384; remaining > 0 && ctx.Err() == nil; {
		command, flush, err := reader.read()
		if flush || errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil || command != "command=ls-refs" && command != "command=fetch" {
			break
		}
		var haves []string
		arguments := false
		for {
			remaining--
			if remaining <= 0 {
				return refuseTransfer(output, errors.New("too many Git check negotiation packets"))
			}
			line, size, err := reader.readFrame()
			if err != nil {
				return err
			}
			if size == 0 && arguments {
				break
			}
			if size == 1 && !arguments {
				arguments = true
				continue
			}
			if size < 4 {
				return refuseTransfer(output, errors.New("invalid Git check negotiation"))
			}
			if !arguments || command == "command=ls-refs" || line == "wait-for-done" {
				continue
			}
			id, ok := strings.CutPrefix(line, "have ")
			if !ok || len(id) != idLength || !validObjectID(id) {
				return refuseTransfer(output, errors.New("the Git check remote does not serve objects"))
			}
			haves = append(haves, id)
		}
		if command == "command=fetch" {
			available, err := checkHaves(ctx, git, incoming, mirrors, haves)
			if err != nil {
				return refuseTransfer(output, err)
			}
			if err := writePacket(output, "acknowledgments"); err != nil {
				return err
			}
			if len(available) == 0 {
				if err := writePacket(output, "NAK"); err != nil {
					return err
				}
			}
			for _, id := range available {
				if err := writePacket(output, "ACK "+id); err != nil {
					return err
				}
			}
		}
		if err := writeFlush(output); err != nil {
			return err
		}
	}
	return refuseTransfer(output, errors.New("invalid or expired Git check negotiation"))
}

func checkHaves(ctx context.Context, git, incoming string, mirrors []mirrorObjects, haves []string) ([]string, error) {
	if len(haves) == 0 {
		return nil, nil
	}
	// Incoming objects came from the sandbox. Mirror objects are eligible
	// only through a completed view, even if another transfer has already
	// written more objects or moved the live refs.
	ours, err := checkObjectTypes(ctx, git, incoming, haves)
	if err != nil {
		return nil, err
	}
	available := make(map[string]bool)
	var uploadedCommits []string
	for i, id := range haves {
		switch {
		case ours[i] == "commit":
			uploadedCommits = append(uploadedCommits, id)
		case ours[i] != "missing":
			available[id] = true
		}
	}
	if len(uploadedCommits) != 0 {
		var revisions strings.Builder
		for _, id := range uploadedCommits {
			revisions.WriteString(id + "\n")
		}
		var objects []string
		for _, mirror := range mirrors {
			objects = append(objects, mirror.objectDirectory())
			for _, tip := range mirror.View.Tips {
				revisions.WriteString("^" + tip + "\n")
			}
		}
		// Incoming branches are complete sandbox uploads, even when
		// the branch list is incomplete. Stop there only for connectivity,
		// never for policy. An earlier upload may still have its commit object after a
		// formerly shared ancestor or tree has aged out of a mirror.
		// Asking Git to resend is safe if those dependencies are missing.
		cmd := gitCommand(withObjectDirectories(ctx, objects), git, incoming, "",
			"--no-replace-objects", "rev-list", "--objects", "--quiet", "--not", "--branches", "--not", "--stdin")
		cmd.Stdin = strings.NewReader(revisions.String())
		if cmd.Run() == nil {
			for _, id := range uploadedCommits {
				available[id] = true
			}
		}
	}
	for _, mirror := range mirrors {
		var candidates []string
		for _, id := range haves {
			if !available[id] {
				candidates = append(candidates, id)
			}
		}
		if len(candidates) != 0 && len(mirror.View.Tips) != 0 {
			if err := acknowledgeMirrorCommits(ctx, git, mirror, candidates, available); err != nil {
				return nil, err
			}
		}
	}
	var acknowledged []string
	for _, id := range haves {
		if available[id] {
			acknowledged = append(acknowledged, id)
		}
	}
	return acknowledged, nil
}

func acknowledgeMirrorCommits(ctx context.Context, git string, mirror mirrorObjects, candidates []string, available map[string]bool) error {
	kinds, err := checkObjectTypes(ctx, git, mirror.Dir, candidates)
	if err != nil {
		return err
	}
	var revisions strings.Builder
	for i, id := range candidates {
		if kinds[i] == "commit" {
			revisions.WriteString(id + "\n")
		}
	}
	if revisions.Len() == 0 {
		return nil
	}
	for _, tip := range mirror.View.Tips {
		revisions.WriteString("^" + tip + "\n")
	}
	// Bound the walk's output for large divergent histories. An incomplete
	// walk cannot certify any of these candidates as reachable.
	bounded := context.WithValue(ctx, checkInspectionKey{}, &inspectionBudget{outputLeft: 4 << 20, commandsLeft: 1})
	unreachable, err := localGit(bounded, git, mirror.Dir, revisions.String(), "rev-list", "--stdin")
	if err != nil {
		return nil
	}
	outside := make(map[string]bool)
	for _, id := range strings.Fields(string(unreachable)) {
		outside[id] = true
	}
	for i, id := range candidates {
		if kinds[i] == "commit" && !outside[id] {
			available[id] = true
		}
	}
	return nil
}

func checkObjectTypes(ctx context.Context, git, repository string, ids []string) ([]string, error) {
	lookup := strings.Join(ids, "\n") + "\n"
	output, err := localGit(ctx, git, repository, lookup, "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(output), "\n"), "\n")
	if len(lines) != len(ids) {
		return nil, errors.New("incomplete Git check negotiation")
	}
	for i, line := range lines {
		id, kind, ok := strings.Cut(line, " ")
		if !ok || id != ids[i] || kind == "" {
			return nil, errors.New("invalid Git check negotiation result")
		}
		lines[i] = kind
	}
	return lines, nil
}

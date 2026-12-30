package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

type incompleteHistory struct{ ref, source string }

const unshallow = "run git fetch --unshallow REMOTE, replacing REMOTE with the source that has the missing history"

func (e incompleteHistory) omission() string {
	return fmt.Sprintf("Git omitted %s from %s because history is incomplete.", strconv.QuoteToASCII(e.ref), e.source)
}

func (e incompleteHistory) Error() string {
	where := "In the repository on that server"
	if e.source == "the sandbox" {
		where = "In the sandbox"
	}
	return e.omission() + " " + where + ", " + unshallow + ", then retry."
}

// SSH and Git share stderr. Even a remote: prefix without a final
// newline can precede a real local warning. A false match can refuse
// this transfer but must never let an incomplete snapshot through.
type shallowWarnings struct {
	pending  []byte
	source   string
	warnings io.Writer
	failure  error
}

var omittedRef = regexp.MustCompile(`warning: rejected (refs/[^[:space:]]+) because shallow roots are not allowed to be updated`)

func (w *shallowWarnings) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		line, rest, complete := bytes.Cut(p, []byte{'\n'})
		w.pending = append(w.pending, line...)
		if !complete {
			// Bound an unterminated login banner while keeping a full Git warning.
			if len(w.pending) > 65536 {
				w.pending = append(w.pending[:0], w.pending[len(w.pending)-32768:]...)
			}
			break
		}
		if found := omittedRef.FindSubmatch(w.pending); found != nil {
			err := incompleteHistory{string(found[1]), w.source}
			if w.warnings != nil {
				fetch := "git fetch REMOTE"
				if strings.HasPrefix(err.ref, "refs/tags/") {
					fetch = "git fetch --tags REMOTE"
				}
				fmt.Fprintln(w.warnings, "Warning:", err.omission(), "In the sandbox, run", fetch, "using a remote with that ref and its history. Relaunching will not import it. If only the host has it, save your work, complete the host history and create a new sandbox clone.")
			} else if w.failure == nil {
				w.failure = err
			}
		}
		w.pending = w.pending[:0]
		p = rest
	}
	return n, nil
}

func (cmd *relayCommand) fetchHistory(source string, warnings io.Writer) error {
	watch := &shallowWarnings{source: source, warnings: warnings}
	cmd.Env = append(cmd.Env, "LC_ALL=C")
	cmd.Stderr = watch
	err := cmd.runWrite()
	if watch.failure != nil {
		return watch.failure
	}
	return err
}

func requireComplete(ctx context.Context, git, repo string) error {
	out, err := gitCommand(ctx, git, repo, "", "rev-parse", "--is-shallow-repository").Output()
	if err != nil || string(out) != "false\n" && string(out) != "true\n" {
		return errors.New("could not check whether Git history is complete")
	}
	if string(out) == "true\n" {
		return errors.New("Git relay requires complete history")
	}
	return nil
}

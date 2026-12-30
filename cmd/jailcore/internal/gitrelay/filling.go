package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
)

// FilledCopies records only the independent repositories installed for a
// new clone. The lifecycle owner rolls them back with the clone.
type FilledCopies struct{ paths []string }

func (f *FilledCopies) Rollback(ctx context.Context, root string, out io.Writer) error {
	if len(f.paths) == 0 {
		return nil
	}
	_, unlock, err := lockRegistration(ctx, root, out)
	if err != nil {
		return err
	}
	defer unlock()
	return f.remove()
}

func (f *FilledCopies) remove() error {
	var result error
	for _, path := range f.paths {
		result = errors.Join(result, os.RemoveAll(path))
	}
	f.paths = nil
	return result
}

// Only an initial fill can have this marker. Remove it before the
// sandbox can upload anything, even on retry after clone publication.
const initialFill = "jailbox-initial-fill"

func (state StateLayout) fillCopies(ctx context.Context, git string, checkout Checkout, clone string, remotes []string, refs string, created *FilledCopies, out io.Writer) error {
	incoming, _ := state.CachePath(IncomingCache, "")
	replace, err := state.prepareIncoming(incoming, out)
	if err != nil {
		return err
	}
	if replace {
		if err := created.fill(ctx, git, checkout, clone, incoming, "create refs/heads/"+checkout.Branch+" "+checkout.Commit+"\n", true); err != nil {
			return err
		}
	}
	for _, name := range remotes {
		mirror, err := state.CachePath(MirrorCache, name)
		if err != nil {
			return err
		}
		view, err := readMirrorView(mirror)
		if err != nil {
			return err
		}
		if view != nil {
			continue
		}
		if err := os.RemoveAll(mirror); err != nil {
			return err
		}
		var updates strings.Builder
		for line := range strings.Lines(refs) {
			if tail, ok := strings.CutPrefix(line, " refs/remotes/"+name+"/"); ok {
				updates.WriteString("create refs/heads/" + tail)
			}
		}
		if updates.Len() != 0 {
			if err := created.fill(ctx, git, checkout, clone, mirror, updates.String(), false); err != nil {
				return err
			}
		}
	}
	return nil
}

// Keep completed snapshots. A failed branch refresh can also leave the
// only copy of sandbox work. Move that aside unless we know for certain
// that the repository came from an interrupted initial fill.
func (state StateLayout) prepareIncoming(incoming string, out io.Writer) (bool, error) {
	info, err := os.Lstat(incoming)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return false, errors.New("invalid incoming Git relay repository")
	}
	marker, err := privatefile.Read(filepath.Join(incoming, branchSnapshotFile), 32)
	if err != nil {
		return false, err
	}
	if marker != nil {
		if string(marker) != "complete\n" {
			return false, errors.New("invalid sandbox branch snapshot marker")
		}
		return false, nil
	}
	pending, err := privatefile.Read(filepath.Join(incoming, initialFill), 32)
	if err != nil {
		return false, err
	}
	if string(pending) == "pending\n" {
		return true, os.RemoveAll(incoming)
	}
	backup, err := os.MkdirTemp(state.root, ".recovery-")
	if err != nil {
		return false, err
	}
	if err := os.Rename(incoming, filepath.Join(backup, "incoming")); err != nil {
		return false, errors.Join(err, os.Remove(backup))
	}
	fmt.Fprintf(out, "Warning: Kept previous sandbox history in %q. Check it for unpublished work.\n", backup)
	return true, nil
}

func (f *FilledCopies) fill(ctx context.Context, git string, checkout Checkout, clone, dest, updates string, incoming bool) error {
	err := prepareRepository(ctx, checkout.Root, dest, func(root, tmp string) error {
		if err := initBare(ctx, git, tmp, checkout); err != nil {
			return err
		}
		if err := copyObjects(ctx, filepath.Join(clone, ".git", "objects"), filepath.Join(tmp, "objects")); err != nil {
			return err
		}
		if _, err := writeLocalGit(ctx, git, tmp, updates, "update-ref", "--stdin"); err != nil {
			return err
		}
		if incoming {
			return privatefile.Write(tmp, initialFill, []byte("pending\n"), 0600)
		}
		return nil
	})
	if err == nil {
		f.paths = append(f.paths, dest)
	}
	return err
}

type copyReader struct {
	ctx  context.Context
	file *os.File
}

func (r copyReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(buf)
}

func copyObjects(ctx context.Context, src, dst string) error {
	return filepath.WalkDir(src, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		if !entry.Type().IsRegular() {
			return errors.New("unexpected file in sandbox Git object store")
		}
		input, err := os.Open(path)
		if err != nil {
			return err
		}
		defer input.Close()
		output, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0444)
		if err != nil {
			return err
		}
		_, err = io.Copy(output, copyReader{ctx, input})
		return errors.Join(err, output.Close())
	})
}

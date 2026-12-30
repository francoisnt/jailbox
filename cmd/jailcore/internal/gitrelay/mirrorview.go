package gitrelay

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"golang.org/x/sys/unix"
)

const mirrorViewFile = "jailbox-upstream-view"

type addressError struct{ error }

type mirrorView struct {
	Address string
	Random  *bool // absent on views written before the address kind was recorded
	Tips    []string
}

type mirrorAddress struct {
	id     string
	random bool
}

// Launch holds both project locks. Later refreshes hold the mirror lock.
// Bind even an unfinished fetch to its address before Git can write objects.
// Update the session only after discarding a known different copy, so an
// interrupted reset cannot make a retry reuse that copy.
func (state StateLayout) bindMirror(ctx context.Context, m LaunchManifest, u *upstream, fetch, push string) (mirrorAddress, bool, error) {
	mirror := u.mirror
	view, err := readMirrorView(mirror)
	if err != nil {
		return mirrorAddress{}, false, err
	}
	launch := fetch == ""
	if launch {
		fetch, err = u.effectiveURLs(ctx, false)
		if err != nil {
			return mirrorAddress{}, false, addressError{err}
		}
	}
	if push == "" {
		push, err = u.effectiveURLs(ctx, true)
		if err != nil {
			return mirrorAddress{}, false, addressError{err}
		}
	}
	digest, sensitive := addressFingerprint(fetch, push)
	name := filepath.Base(mirror) + ".binding"
	data, err := privatefile.Read(filepath.Join(u.session, name), 128)
	if err != nil {
		return mirrorAddress{}, false, err
	}
	if data != nil && (len(data) != 128 || !validObjectID(string(data[:64])) || !validObjectID(string(data[64:]))) {
		return mirrorAddress{}, false, errors.New("invalid Git relay session address binding")
	}
	same := data != nil && string(data[:64]) == digest
	address := mirrorAddress{random: sensitive}
	if !sensitive {
		address.id = digest
	} else if same {
		address.id = string(data[64:])
	} else {
		var nonce [32]byte
		rand.Read(nonce[:])
		address.id = hex.EncodeToString(nonce[:])
	}
	complete := view != nil && view.Random != nil && *view.Random == address.random && view.Address == address.id
	switch {
	case launch && view != nil && view.Random != nil && *view.Random && address.random && data == nil:
		// Across sessions two sensitive addresses cannot be compared. Keep
		// negotiation data private until activation isolates the new history.
		complete = false
		if err := os.Remove(filepath.Join(mirror, mirrorViewFile)); err != nil {
			return mirrorAddress{}, false, err
		}
	case view != nil && !complete || data != nil && !same:
		if err := state.recoverMirror(ctx, m, u.remote, mirror); err != nil {
			return mirrorAddress{}, false, err
		}
		complete = false
	}
	if !same {
		if err := privatefile.Write(u.session, name, []byte(digest+address.id), 0600); err != nil {
			return mirrorAddress{}, false, err
		}
	}
	return address, complete, nil
}

func addressFingerprint(fetch, push string) (digest string, sensitive bool) {
	hash := sha256.New()
	fmt.Fprintf(hash, "%d:%s%d:%s", len(fetch), fetch, len(push), push)
	digest = hex.EncodeToString(hash.Sum(nil))
	_, safeFetch := hostinputs.Destination(fetch)
	_, safePush := hostinputs.Destination(push)
	return digest, !safeFetch || !safePush
}

func readMirrorView(mirror string) (_ *mirrorView, err error) {
	defer func() {
		if err != nil {
			err = cacheInspectionError{mirror, err}
		}
	}()
	data, err := privatefile.Read(filepath.Join(mirror, mirrorViewFile), 4<<20)
	if err != nil || data == nil {
		return nil, err
	}
	var view mirrorView
	if json.Unmarshal(data, &view) != nil || len(view.Address) != 64 || !validObjectID(view.Address) {
		return nil, errors.New("invalid completed Git relay mirror view")
	}
	for _, tip := range view.Tips {
		if !validObjectID(tip) {
			return nil, errors.New("invalid commit in completed Git relay mirror view")
		}
	}
	return &view, nil
}

func recordMirrorView(ctx context.Context, git, mirror string, address mirrorAddress) error {
	tips, err := destinationTips(ctx, git, mirror)
	if err != nil {
		return err
	}
	data, err := json.Marshal(mirrorView{Address: address.id, Random: &address.random, Tips: tips})
	if err != nil {
		return err
	}
	return privatefile.Write(mirror, mirrorViewFile, data, 0600)
}

// Check receive-pack can use mirror objects as thin-pack bases and Git may
// copy those bases into incoming. The host seed must therefore be removed
// before the first view becomes usable, even when negotiation filters IDs.
func (state StateLayout) activateMirrorView(ctx context.Context, m LaunchManifest, mirror string, address mirrorAddress) error {
	git := string(m.Git)
	staging, err := os.MkdirTemp(state.root, mirrorTempPrefix)
	if err != nil {
		return err
	}
	preserveSeed := false
	defer func() {
		if !preserveSeed {
			os.RemoveAll(staging)
		}
	}()
	clean := filepath.Join(staging, "mirror")
	if err := CreateBareRepository(ctx, git, m.checkout(), clean, ""); err != nil {
		return err
	}
	if err := configureMirror(ctx, git, clean, m.sessionDir()); err != nil {
		return err
	}
	if err := copyMirrorHistory(ctx, git, mirror, clean); err != nil {
		return err
	}
	head, err := localGit(ctx, git, mirror, "", "symbolic-ref", "HEAD")
	if err != nil {
		return err
	}
	if _, err := writeLocalGit(ctx, git, clean, "", "symbolic-ref", "HEAD", strings.TrimSuffix(string(head), "\n")); err != nil {
		return err
	}
	if err := recordMirrorView(ctx, git, clean, address); err != nil {
		return err
	}
	pin, err := acquireLock(ctx, mirror+".view.lock", unix.LOCK_EX, nil, nil)
	if err != nil {
		return err
	}
	defer pin.Close()
	previous := filepath.Join(staging, "seed")
	if err := os.Rename(mirror, previous); err != nil {
		return err
	}
	if err := os.Rename(clean, mirror); err != nil {
		if restoreErr := os.Rename(previous, mirror); restoreErr != nil {
			preserveSeed = true
			return errors.New("could not replace the Git relay mirror; its previous contents were retained")
		}
		return err
	}
	return nil
}

type objectDirectoriesKey struct{}

func withObjectDirectories(ctx context.Context, directories []string) context.Context {
	return context.WithValue(ctx, objectDirectoriesKey{}, directories)
}

func alternateObjectEnvironment(directories []string) string {
	quoted := make([]string, 0, len(directories))
	for _, directory := range directories {
		// Git accepts C-quoted paths containing the separator. Use byte
		// escapes so paths that aren't UTF-8 round-trip as well.
		var value strings.Builder
		value.WriteByte('"')
		for i := range len(directory) {
			c := directory[i]
			if c == '"' || c == '\\' || c < 32 || c >= 127 {
				value.WriteString(fmt.Sprintf("\\%03o", c))
			} else {
				value.WriteByte(c)
			}
		}
		value.WriteByte('"')
		quoted = append(quoted, value.String())
	}
	return "GIT_ALTERNATE_OBJECT_DIRECTORIES=" + strings.Join(quoted, string(os.PathListSeparator))
}

type mirrorObjects struct {
	Dir  string
	View mirrorView
}

func (state StateLayout) pinMirrorObjects(ctx context.Context, m LaunchManifest) ([]mirrorObjects, func(), error) {
	var locks []*os.File
	release := func() {
		for _, lock := range locks {
			lock.Close()
		}
		locks = nil
	}
	var views []mirrorObjects
	for _, remote := range toStrings(m.Remotes) {
		mirror, err := state.CachePath(MirrorCache, remote)
		if err != nil {
			release()
			return nil, nil, err
		}
		lock, err := acquireLock(ctx, mirror+".view.lock", unix.LOCK_SH, nil, nil)
		if err != nil {
			release()
			return nil, nil, err
		}
		locks = append(locks, lock)
		view, err := readMirrorView(mirror)
		if err != nil {
			release()
			return nil, nil, err
		}
		if view != nil {
			views = append(views, mirrorObjects{Dir: mirror, View: *view})
		}
	}
	return views, release, nil
}

func (mirror mirrorObjects) objectDirectory() string {
	return filepath.Join(mirror.Dir, "objects")
}

// The relay verified packed objects on arrival. Git can reuse their
// compressed data directly. For loose objects a normal fetch is essential
// because pack-objects can trust a filename without rechecking the hash.
func copyMirrorHistory(ctx context.Context, git, mirror, clean string) error {
	if err := requireComplete(ctx, git, mirror); err != nil {
		return cacheInspectionError{mirror, err}
	}
	entries, err := os.ReadDir(filepath.Join(mirror, "objects"))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if len(entry.Name()) != 2 {
			continue
		}
		fetch := gitCommand(ctx, git, clean, "file", "--no-replace-objects", "-c", "fetch.unpackLimit=1", "fetch", "--atomic", "--no-tags", "--no-auto-gc", "--no-write-fetch-head", "--", mirror, "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
		if err := fetch.runWrite(); err != nil {
			return writeFailure("could not isolate the fetched Git relay mirror history", err)
		}
		return nil
	}
	refs, err := inspectionOutput(localGitCommand(ctx, git, mirror, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads/", "refs/tags/"))
	if err != nil {
		return errors.New("could not list fetched Git relay refs")
	}
	var ids, updates strings.Builder
	for line := range strings.Lines(string(refs)) {
		id, ref, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if !ok || !validObjectID(id) {
			return errors.New("invalid fetched Git relay ref")
		}
		ids.WriteString(id + "\n")
		updates.WriteString("create " + ref + " " + id + "\n")
	}
	if ids.Len() == 0 {
		return nil
	}
	if _, err := writeLocalGit(ctx, git, mirror, ids.String(), "pack-objects", "-q", "--revs", "--delta-base-offset", filepath.Join(clean, "objects", "pack", "pack")); err != nil {
		return err
	}
	_, err = writeLocalGit(ctx, git, clean, updates.String(), "update-ref", "--stdin")
	return err
}

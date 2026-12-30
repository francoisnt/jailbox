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

type mirrorView struct {
	Address string
	Tips    []string
}

func mirrorAddress(ctx context.Context, m LaunchManifest, hooks, mirror, name string) (string, error) {
	up, err := newUpstream(ctx, m, hooks, mirror, name, os.Environ())
	if err != nil {
		return "", err
	}
	fetch, err := up.effectiveURL(ctx, false)
	if err != nil {
		return "", err
	}
	return up.addressFingerprint(ctx, fetch, "")
}

func (u *upstream) addressFingerprint(ctx context.Context, fetch, push string) (string, error) {
	hash := sha256.New()
	fmt.Fprintf(hash, "%d:%s", len(fetch), fetch)
	if push == "" {
		output, err := u.command(ctx, "remote", "get-url", "--all", "--push", u.remote).Output()
		if err != nil || len(output) == 0 || string(output) == "\n" {
			return "", fmt.Errorf("could not establish the effective addresses of host remote %s", u.remote)
		}
		push = strings.TrimSuffix(string(output), "\n")
	}
	fmt.Fprintf(hash, "%d:%s", len(push), push)
	digest := hex.EncodeToString(hash.Sum(nil))
	_, safeFetch := hostinputs.Destination(fetch)
	_, safePush := hostinputs.Destination(push)
	if safeFetch && safePush {
		return digest, nil
	}

	// Keep the address comparison inside this SSH generation. Only an
	// independent random ID reaches the durable view. The mirror lock
	// serializes this binding, and a new generation cannot reuse it.
	name := filepath.Base(u.mirror) + ".binding"
	data, err := privatefile.Read(filepath.Join(u.session, name), 128)
	if err != nil {
		return "", err
	}
	if len(data) == 128 && string(data[:64]) == digest && validObjectID(string(data[64:])) {
		return string(data[64:]), nil
	}
	var nonce [32]byte
	rand.Read(nonce[:])
	id := hex.EncodeToString(nonce[:])
	return id, privatefile.Write(u.session, name, []byte(digest+id), 0600)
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

func recordMirrorView(ctx context.Context, git, mirror, address string) error {
	tips, err := destinationTips(ctx, git, mirror)
	if err != nil {
		return err
	}
	data, err := json.Marshal(mirrorView{Address: address, Tips: tips})
	if err != nil {
		return err
	}
	return privatefile.Write(mirror, mirrorViewFile, data, 0600)
}

// Check receive-pack can use mirror objects as thin-pack bases and Git may
// copy those bases into incoming. The host seed must therefore be removed
// before the first view becomes usable, even when negotiation filters IDs.
func (state StateLayout) activateMirrorView(ctx context.Context, m LaunchManifest, mirror, address string) error {
	git := string(m.Git)
	staging, err := os.MkdirTemp(state.root, ".mirror-view-")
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
	fetch := gitCommand(ctx, git, clean, "file", "--no-replace-objects", "fetch", "--atomic", "--no-tags",
		"--no-auto-gc", "--no-write-fetch-head", "--", mirror, "+refs/heads/*:refs/heads/*", "+refs/tags/*:refs/tags/*")
	if err := fetch.runWrite(); err != nil {
		return writeFailure("could not isolate the fetched Git relay mirror history", err)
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

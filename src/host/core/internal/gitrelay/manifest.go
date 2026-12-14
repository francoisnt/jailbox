package gitrelay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/francoisnt/jailbox/internal/pathpolicy"

	"golang.org/x/sys/unix"
)

const manifestFile = "manifest.json"

var errNoLaunchManifest = errors.New("the Git relay has not been prepared by a launch")

// LaunchManifest records the host decisions of the launch that created the
// running sandbox. Relay operations read it instead of the sandbox or the
// host project configuration. Paths and remote names are bytes so JSON keeps
// non-UTF-8 names unchanged.
type LaunchManifest struct {
	launchSession `json:"-"`
	Mode          Mode      `json:"mode"`
	Allow         PushAllow `json:"allow"`
	ProjectConfig bool      `json:"project_config"`
	Project       []byte    `json:"project"`
	Commit        string    `json:"commit"`
	Git           []byte    `json:"git"`
	RootWritable  bool      `json:"root_writable"`
	ReadOnly      [][]byte  `json:"readonly"`
	Writable      [][]byte  `json:"writable"`
	ReviewPaths   [][]byte  `json:"review_paths"`
	Anchors       [][]byte  `json:"anchors"`
	Hidden        [][]byte  `json:"hidden"`
	Remotes       [][]byte  `json:"remotes"`
	Review        []byte    `json:"review"`
	ReviewAddress string    `json:"review_address"`
	ReviewReady   bool      `json:"review_ready"`
	Container     string    `json:"container"`
	SSHGeneration string    `json:"ssh_generation"`
	SSHConfig     []byte    `json:"ssh_config"`
}

// Only the host side of the SSH generation contains connection data. The
// retained manifest supports local review and delivery after stop.
type launchSession struct {
	Generation string
	Scope      string
	Addresses  []remoteDefinition
}

type remoteDefinition struct {
	Name        []byte
	Settings    string
	Destination string
}

func (m LaunchManifest) sessionDir() string {
	return filepath.Join(filepath.Dir(string(m.SSHConfig)), "git-relay-"+m.SSHGeneration)
}

func (m *LaunchManifest) loadSession() error {
	data, err := readPrivateFile(filepath.Join(m.sessionDir(), "scope.json"), 1<<20)
	var session launchSession
	if err != nil || json.Unmarshal(data, &session) != nil || session.Generation != m.SSHGeneration ||
		len(session.Addresses) != len(m.Remotes) || (m.ProjectConfig || m.Mode == ModeDirect) && len(session.Scope) != 64 {
		return errScope
	}
	for i, address := range session.Addresses {
		if string(address.Name) != string(m.Remotes[i]) || m.ProjectConfig && len(address.Settings) != 64 || m.Mode == ModeDirect && len(address.Destination) != 64 {
			return errScope
		}
	}
	m.launchSession = session
	return nil
}

func (state StateLayout) readActiveManifest() (LaunchManifest, error) {
	m, err := state.readManifest()
	if err == nil {
		err = m.loadSession()
	}
	return m, err
}

func toBytes(values []string) [][]byte {
	result := make([][]byte, 0, len(values))
	for _, value := range values {
		result = append(result, []byte(value))
	}
	return result
}

func toStrings(values [][]byte) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, string(value))
	}
	return result
}

func (m LaunchManifest) policy() pathpolicy.PathPolicy {
	return pathpolicy.PathPolicy{RootWritable: m.RootWritable, ReadOnly: toStrings(m.ReadOnly),
		Writable: toStrings(m.Writable), Review: toStrings(m.ReviewPaths), Anchors: toStrings(m.Anchors), Hidden: toStrings(m.Hidden)}
}

func (m LaunchManifest) checkout() Checkout {
	return Checkout{Root: string(m.Project), Commit: m.Commit}
}

func (m LaunchManifest) registration() Registration {
	return Registration{Remote: ReviewRemote{Name: string(m.Review), Address: m.ReviewAddress}, Available: m.ReviewReady}
}

func (m LaunchManifest) authorization() (Authorization, error) {
	return NewAuthorization(m.Mode, toStrings(m.Remotes), m.registration())
}

func (m LaunchManifest) valid() bool {
	_, err := m.authorization()
	return err == nil && m.Mode != ModeOff && filepath.IsAbs(string(m.Project)) &&
		filepath.IsAbs(string(m.Git)) && validObjectID(m.Commit) && len(m.SSHGeneration) == 64 && validObjectID(m.SSHGeneration)
}

// readPrivateFile reads a small regular file that only this user can access.
// A missing file returns nil data and no error.
func readPrivateFile(path string, limit int64) ([]byte, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err == unix.ENOENT {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not open %s", filepath.Base(path))
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil || info.Mode&unix.S_IFMT != unix.S_IFREG ||
		info.Mode&0077 != 0 || info.Uid != uint32(os.Getuid()) {
		return nil, fmt.Errorf("unsafe %s", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("could not read %s", filepath.Base(path))
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

// writePrivateFile publishes complete contents atomically.
func writePrivateFile(directory, name string, data []byte, mode os.FileMode) (err error) {
	file, err := os.CreateTemp(directory, "."+name+"-")
	if err != nil {
		return fmt.Errorf("could not prepare %s: %w", name, err)
	}
	temporary := file.Name()
	defer func() {
		if cleanupErr := os.Remove(temporary); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
			err = errors.Join(err, fmt.Errorf("could not clean up %s: %w", name, cleanupErr))
		}
	}()
	_, writeErr := file.Write(data)
	chmodErr := file.Chmod(mode)
	closeErr := file.Close()
	if err := errors.Join(writeErr, chmodErr, closeErr); err != nil {
		return err
	}
	if err := os.Rename(temporary, filepath.Join(directory, name)); err != nil {
		return fmt.Errorf("could not publish %s: %w", name, err)
	}
	return nil
}

func (state StateLayout) writeManifest(m LaunchManifest) error {
	if !m.valid() {
		return errors.New("invalid Git relay launch manifest")
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writePrivateFile(state.root, manifestFile, data, 0600)
}

func (state StateLayout) readManifest() (LaunchManifest, error) {
	var m LaunchManifest
	data, err := readPrivateFile(filepath.Join(state.root, manifestFile), 1<<20)
	if err != nil {
		return m, err
	}
	if data == nil {
		return m, errNoLaunchManifest
	}
	if err := json.Unmarshal(data, &m); err != nil || !m.valid() {
		return LaunchManifest{}, errors.New("invalid Git relay launch manifest")
	}
	return m, nil
}

// sshGeneration identifies the existing SSH generation without recording
// private keys or relying on a configuration pathname reused by later launches.
func sshGeneration(config string) (string, error) {
	publicKey, err := os.ReadFile(filepath.Join(filepath.Dir(config), "key.pub"))
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(publicKey)
	return hex.EncodeToString(digest[:]), nil
}

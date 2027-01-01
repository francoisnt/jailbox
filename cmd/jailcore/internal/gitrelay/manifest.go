package gitrelay

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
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
	data, err := privatefile.Read(filepath.Join(m.sessionDir(), "scope.json"), 1<<20)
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
		Writable: toStrings(m.Writable), Review: toStrings(m.ReviewPaths), Anchors: toStrings(m.Anchors)}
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
	return err == nil && filepath.IsAbs(string(m.Project)) &&
		filepath.IsAbs(string(m.Git)) && validObjectID(m.Commit) && len(m.SSHGeneration) == 64 && validObjectID(m.SSHGeneration)
}

func (state StateLayout) writeManifest(m LaunchManifest) error {
	if !m.valid() {
		return errors.New("invalid Git relay launch manifest")
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return privatefile.Write(state.root, manifestFile, data, 0600)
}

func (state StateLayout) readManifest() (LaunchManifest, error) {
	m, err := state.launchSettings()
	if err == nil {
		err = state.checkProject(m)
	}
	return m, err
}

func (state StateLayout) checkProject(m LaunchManifest) error {
	return projectidentity.RequireGit(filepath.Dir(state.root), string(m.Project))
}

// Launch must still validate the previous scope while Git is suspended.
func (state StateLayout) launchSettings() (LaunchManifest, error) {
	var m LaunchManifest
	data, err := privatefile.Read(filepath.Join(state.root, manifestFile), 1<<20)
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

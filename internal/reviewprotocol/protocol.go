// Package reviewprotocol defines the public data exchanged by the host review commands.
package reviewprotocol

import "github.com/francoisnt/jailbox/internal/configapi"

const (
	ReviewAgain = configapi.ReviewAgain
	Applied     = configapi.Applied
)

// Prepared describes a single immutable candidate. Byte fields encode Git
// filenames and contents losslessly, including non-UTF-8 data.
type Prepared struct {
	Branch       []byte            `json:"branch"`
	Remote       []byte            `json:"remote"`
	Candidate    string            `json:"candidate"`
	Token        string            `json:"token"`
	Commits      []Commit          `json:"commits"`
	Files        []File            `json:"files"`
	LaunchInputs bool              `json:"launch_inputs"`
	Blobs        map[string][]byte `json:"blobs"`
	OmittedBlobs map[string]int64  `json:"omitted_blobs"`
}

type Commit struct {
	ID      string   `json:"id"`
	Parent  string   `json:"parent"`
	Changes []Change `json:"changes"`
}

type File struct {
	Path   []byte `json:"path"`
	Status string `json:"status"`
}

type Change struct {
	File
	Before Object `json:"before"`
	After  Object `json:"after"`
	Review bool   `json:"review_required"`
}

type Object struct {
	Mode string `json:"mode"`
	ID   string `json:"id"`
}

type Result struct {
	Result  string `json:"result"`
	Message string `json:"message"`
}

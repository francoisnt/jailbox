// Package readiness defines the private SSH batch records shared by core and
// the container helper. Arguments and child output retain their original bytes.
package readiness

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
)

const (
	ArgumentLimit = 1 << 20
	OutputLimit   = 16 << 10
	MaxChecks     = 3
)

type Check struct {
	Kind  string
	Args  [][]byte
	Input []byte `json:",omitempty"`
}

type Result struct {
	Kind   string
	Exit   int
	Output []byte `json:",omitempty"`
}

type Buffer struct {
	data  bytes.Buffer
	Limit int
	Extra bool
}

func (b *Buffer) Write(p []byte) (int, error) {
	n := len(p)
	if available := b.Limit - b.data.Len(); n > available {
		p = p[:available]
		b.Extra = true
	}
	_, _ = b.data.Write(p)
	return n, nil
}

func (b *Buffer) Bytes() []byte { return b.data.Bytes() }

var proof = regexp.MustCompile(`^[0-9a-f]{64}\n$`)

func Passed(r Result) bool {
	if r.Exit != 0 {
		return false
	}
	switch r.Kind {
	case "proof":
		return proof.Match(r.Output)
	case "session":
		return bytes.Equal(r.Output, []byte("ok\n"))
	case "denial":
		return bytes.Equal(r.Output, []byte("403"))
	case "lookup", "login-lookup", "downloader", "upstream":
		return true
	}
	return false
}

// DecodeRecord accepts only what the helper's encoder emits. This catches
// duplicate/unknown fields, extra text and truncated records.
func DecodeRecord(line []byte, record *Result) bool {
	if err := json.Unmarshal(line, record); err != nil || record.Exit < 0 || record.Exit > 255 || len(record.Output) > OutputLimit {
		return false
	}
	switch record.Kind {
	case "proof", "session", "denial":
	default:
		if len(record.Output) != 0 {
			return false
		}
	}
	want, err := json.Marshal(record)
	return err == nil && bytes.Equal(want, line)
}

func WriteRecord(out io.Writer, record Result) error { return json.NewEncoder(out).Encode(record) }

// LookupShell is also run via Podman after both SSH lookup contexts pass.
const LookupShell = `
for name do
    [[ $(command -v -- "$name") == "/run/jailbox-sshd/host-commands/$name" &&
        -x "/run/jailbox-sshd/host-commands/$name" ]] || {
        printf "Error: jailbox forwarding shim is unavailable or shadowed for %s\n" "$name" >&2
        exit 1
    }
done`

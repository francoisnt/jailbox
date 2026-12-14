// Package forwardproto carries binary streams over the forwarding socket.
package forwardproto

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strings"
	"time"
)

// RelayURL builds the sandbox's native Git ext transport address.
func RelayURL(version, remote string) string {
	escaped := strings.NewReplacer("%", "%%", " ", "% ").Replace(remote)
	return "ext::" + ContainerHelper + " " + version + " git " + escaped + " %S"
}

const (
	Socket             = "/run/jailbox-forward.sock"
	Project            = "/home/jailbox/project"
	ContainerHelper    = "/usr/local/lib/jailbox/jailbox-container"
	RelayRemotesFile   = "git-relay-remotes"
	CheckRemote        = "jailbox-check"
	CheckRefusal       = "jailbox check refused: "
	CheckNeedsApproval = "jailbox check needs host review: "
	CheckHaveLimit     = 60 // SHA-256 IDs and request metadata fit in DirectoryLimit.
	CheckTipEnv        = "JAILBOX_CHECK_NEGOTIATION_TIP"
	Chunk              = 65536
	DirectoryLimit     = 4096
	TunnelReady        = "ready\n"
	Recovery           = "On the host, run 'jailbox stop' (keeps persistent homes and deletes ephemeral homes). Repeat your original launch with the intended settings, including any --config selection. Use 'jailbox up' only with the matching machine environment."
	Unavailable        = "service unavailable and may be reconnecting. If it does not recover: " + Recovery
)

// D and A carry request metadata. C grants credit for one I chunk.
// An empty I ends stdin. O and E carry output, X is a command exit, and
// S announces a started command before any credit or output. G delivers a
// signal by name, independently of stdin. X carries a single status byte or
// a signal name. F refuses a request; L refuses with permission to run locally.
// P is a readiness challenge or reply. R replaces D and A for a Git relay
// transfer: the service name, a NUL byte and the remote name. Check pushes
// may append a NUL byte and IDs acknowledged in client-side negotiation.
func Receive(r io.Reader, limit uint32) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	size := binary.BigEndian.Uint32(header[1:])
	if size > limit {
		return 0, nil, errors.New("oversized forwarding message")
	}
	payload := make([]byte, size)
	_, err := io.ReadFull(r, payload)
	return header[0], payload, err
}

func Send(w io.Writer, kind byte, payload []byte) error {
	var header [5]byte
	header[0] = kind
	binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
	if _, err := w.Write(header[:]); err != nil {
		return err
	}
	if len(payload) == 0 {
		return nil
	}
	_, err := w.Write(payload)
	return err
}

// EarlyRefusal recovers an explicit refusal after request transmission fails.
// A service may refuse before the client has finished writing the request;
// a failed write does not mean the peer's response is unreadable. Only F
// establishes that nothing ran. Other replies and transport errors remain
// an unknown outcome, and callers must not retry or fall back.
func EarlyRefusal(conn net.Conn) ([]byte, bool) {
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		return nil, false
	}
	kind, data, err := Receive(conn, Chunk)
	return data, err == nil && kind == 'F'
}

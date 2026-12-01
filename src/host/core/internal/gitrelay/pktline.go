package gitrelay

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Git's pkt-line framing: four hexadecimal length digits that include
// themselves, or 0000 for a flush packet.
const maxPacket = 65520

type pktReader struct{ r io.Reader }

// read returns the packet without a trailing newline. flush is true for a
// flush packet.
func (p pktReader) read() (line string, flush bool, err error) {
	var header [4]byte
	if _, err := io.ReadFull(p.r, header[:]); err != nil {
		return "", false, err
	}
	size, err := strconv.ParseUint(string(header[:]), 16, 16)
	if err != nil || size == 1 || size == 2 || size == 3 || size > maxPacket {
		return "", false, errors.New("invalid Git protocol packet")
	}
	if size == 0 {
		return "", true, nil
	}
	data := make([]byte, size-4)
	if _, err := io.ReadFull(p.r, data); err != nil {
		return "", false, err
	}
	return strings.TrimSuffix(string(data), "\n"), false, nil
}

func writePacket(w io.Writer, line string) error {
	if len(line)+5 > maxPacket {
		line = line[:maxPacket-5]
	}
	_, err := fmt.Fprintf(w, "%04x%s\n", len(line)+5, line)
	return err
}

func writeFlush(w io.Writer) error {
	_, err := io.WriteString(w, "0000")
	return err
}

// protocolMessage keeps a diagnostic on one printable line.
func protocolMessage(message string) string {
	message = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, message)
	if len(message) > 400 {
		message = message[:400] + "..."
	}
	return message
}

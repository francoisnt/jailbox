package reviewprotocol

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// TerminalText keeps printing text, tabs and line feeds while exposing
// control bytes and nonprinting Unicode such as direction overrides.
func TerminalText(text []byte) string {
	var safe strings.Builder
	for len(text) != 0 {
		r, width := utf8.DecodeRune(text)
		switch {
		case r == utf8.RuneError && width == 1:
			fmt.Fprintf(&safe, "\\x%02x", text[0])
		case r == '\n' || r == '\t' || unicode.IsPrint(r):
			safe.WriteRune(r)
		case r < 0x80:
			fmt.Fprintf(&safe, "\\x%02x", r)
		default:
			fmt.Fprintf(&safe, "\\u{%04x}", r)
		}
		text = text[width:]
	}
	return safe.String()
}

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

// Use Bash's byte escapes for paths that cannot safely be printed literally.
// ShellQuote returns one argument for a Bash command.
func ShellQuote(value string) string {
	if strings.IndexFunc(value, func(r rune) bool { return r < 32 || r > 126 }) == -1 {
		return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
	}
	var quoted strings.Builder
	quoted.WriteString("$'")
	for _, b := range []byte(value) {
		fmt.Fprintf(&quoted, "\\%03o", b)
	}
	quoted.WriteByte('\'')
	return quoted.String()
}

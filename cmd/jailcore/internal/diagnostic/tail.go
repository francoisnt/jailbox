// Package diagnostic retains bounded output from failed host programs.
package diagnostic

// Tail keeps the end of a program's output, where it usually reports why it
// failed. Inspect it to choose advice, and never repeat private output.
type Tail []byte

const tailLimit = 4096

func (t *Tail) Write(p []byte) (int, error) {
	n := len(p)
	if n >= tailLimit {
		*t = append((*t)[:0], p[n-tailLimit:]...)
	} else {
		*t = append(*t, p...)
		if len(*t) > tailLimit {
			*t = (*t)[len(*t)-tailLimit:]
		}
	}
	return n, nil
}

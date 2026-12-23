package hostinputs

import (
	"crypto/sha256"
	"encoding/hex"
)

// ProjectID keys host state by the physical project path.
func ProjectID(project string) string {
	digest := sha256.Sum256([]byte(project))
	return hex.EncodeToString(digest[:6])
}

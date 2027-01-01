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

// RecoveryAdvice applies when attachment fails after accepting a directory.
const RecoveryAdvice = "Restoring the original settings first may let you save files in an ephemeral home. Run 'jailbox stop' and then 'jailbox' to keep the clone and a persistent home. Stopping deletes an ephemeral home."

package hostinputs

import (
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestLaunchDigest(t *testing.T) {
	inputs := LaunchInputs{
		Project: "/repo", Workspace: "clone", SetupDigest: "setup", RelayScope: "scope",
		RelayMode: "direct", ProjectConfig: "true", Allow: "a,b",
	}
	// Both programs use the same implementation. Check the exact length-prefixed
	// bytes independently so they cannot silently agree on a different format.
	const wire = "5:/repo5:clone5:setup5:scope6:direct4:true3:a,b"
	want := fmt.Sprintf("%x", sha256.Sum256([]byte(wire)))
	if got := inputs.Digest(); string(got) != want {
		t.Fatalf("launch digest %s, want %s", got, want)
	}
}

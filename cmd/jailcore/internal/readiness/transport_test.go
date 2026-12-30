package readiness

import (
	"errors"
	"io"
	"os/exec"
	"testing"
)

func TestFailedTransportWithCompleteRecord(t *testing.T) {
	var b Batch
	b.Denial("proxy", "host", "8")
	reply, err := b.Run(t.Context(), Target{Config: "config", Host: "host", Release: "dev"}, io.Discard, func(cmd *exec.Cmd) error {
		if cmd.Args[0] != "ssh" || cmd.Args[2] != "config" {
			t.Fatal(cmd.Args)
		}
		_, err := io.WriteString(cmd.Stdout, "{\"Kind\":\"denial\",\"Exit\":0,\"Output\":\"NDAz\"}\n")
		if err != nil {
			t.Fatal(err)
		}
		return errors.New("transport failed")
	})
	if err != nil || reply != (Failure{Kind: "denial", Reason: "transport", Status: 255}) {
		t.Fatal(reply, err)
	}
}

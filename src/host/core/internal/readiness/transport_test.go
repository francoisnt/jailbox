package readiness

import (
	"errors"
	"io"
	"os/exec"
	"strings"
	"testing"
)

func TestFailedTransportWithCompleteRecord(t *testing.T) {
	var reply strings.Builder
	err := run(t.Context(), "dev", []string{"config", "host", "downloader", "1", "check-disable"}, &reply, io.Discard, func(cmd *exec.Cmd) error {
		if cmd.Args[0] != "ssh" || cmd.Args[2] != "config" {
			t.Fatal(cmd.Args)
		}
		_, err := io.WriteString(cmd.Stdout, "{\"Kind\":\"downloader\",\"Exit\":0}\n")
		if err != nil {
			t.Fatal(err)
		}
		return errors.New("transport failed")
	})
	if err != nil || reply.String() != "downloader transport 255\n" {
		t.Fatal(reply.String(), err)
	}
}

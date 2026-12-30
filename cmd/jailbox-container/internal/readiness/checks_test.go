package readiness

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/readiness"
)

func TestDiagnosticsStayOffResultStream(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte("#!/bin/sh\necho warning >&2\nprintf 403\nexit \"$STATUS\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	check := readiness.Check{Kind: "denial", Args: [][]byte{[]byte("proxy"), []byte("host"), []byte("3")}}
	request, err := json.Marshal([]readiness.Check{check, check})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{0, 1} {
		t.Setenv("STATUS", strconv.Itoa(status))
		var transcript, diagnostics, want bytes.Buffer
		if err := Serve(bytes.NewReader(request), &transcript, &diagnostics); err != nil {
			t.Fatal(err)
		}
		count := 2 - status // A failed first check stops the batch.
		for range count {
			_ = readiness.WriteRecord(&want, readiness.Result{Kind: "denial", Exit: status, Output: []byte("403")})
		}
		if transcript.String() != want.String() || diagnostics.String() != strings.Repeat("warning\n", count) {
			t.Fatalf("exit %d: stdout %q, stderr %q", status, transcript.String(), diagnostics.String())
		}
	}
}

func TestDenialEvidenceOverflowDoesNotReportCurlTimeout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	fake := "#!/bin/sh\nprintf '%s' '" + strings.Repeat("x", readiness.OutputLimit+1) + "'\nexit 28\n"
	if err := os.WriteFile(filepath.Join(dir, "curl"), []byte(fake), 0o700); err != nil {
		t.Fatal(err)
	}
	record := run(readiness.Check{Kind: "denial", Args: [][]byte{[]byte("proxy"), []byte("host"), []byte("3")}}, io.Discard)
	if record.Exit != 1 || len(record.Output) != readiness.OutputLimit {
		t.Fatalf("oversized denial evidence recorded %d bytes with exit %d", len(record.Output), record.Exit)
	}
}

package readiness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/readiness"
)

func TestDownloaderDiagnosticsStayOffResultStream(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	tool := filepath.Join(dir, "jailbox-manage-proxy")
	diagnostic := `{"Kind":"session","Exit":0,"Output":"b2sK"}` + "\n" + strings.Repeat("x", readiness.OutputLimit+1)
	checks := []readiness.Check{
		{Kind: "downloader", Args: [][]byte{[]byte("check-disable")}},
		{Kind: "session", Input: []byte("printf 'ok\\n'")},
	}
	request, err := json.Marshal(checks)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{0, 42} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fake := fmt.Sprintf("#!/bin/sh\nprintf '%%s' '%s'\nexit %d\n", diagnostic, status)
			if err := os.WriteFile(tool, []byte(fake), 0o700); err != nil {
				t.Fatal(err)
			}
			var transcript, diagnostics bytes.Buffer
			if err := Serve(bytes.NewReader(request), &transcript, &diagnostics); err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			_ = readiness.WriteRecord(&want, readiness.Result{Kind: "downloader", Exit: status})
			if status == 0 {
				_ = readiness.WriteRecord(&want, readiness.Result{Kind: "session", Output: []byte("ok\n")})
			}
			if !bytes.Equal(transcript.Bytes(), want.Bytes()) {
				t.Fatalf("unexpected result stream of %d bytes, want %q", transcript.Len(), want.String())
			}
			if diagnostics.String() != diagnostic {
				t.Fatalf("got %d diagnostic bytes, want %d unmodified bytes", diagnostics.Len(), len(diagnostic))
			}
		})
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

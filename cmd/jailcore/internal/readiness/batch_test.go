package readiness

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/readiness"
)

func TestForwardingRequestContainsOnlyChallenge(t *testing.T) {
	challenge := strings.Repeat("a", 64)
	proof := strings.Repeat("b", 64)
	var b Batch
	b.Proof(Proof{challenge, proof})
	b.Downloader("")

	data, err := json.Marshal(b.checks)
	if err != nil {
		t.Fatal(err)
	}
	var checks []readiness.Check
	if err := json.Unmarshal(data, &checks); err != nil {
		t.Fatal(err)
	}
	if len(checks[0].Args) != 1 || string(checks[0].Args[0]) != challenge {
		t.Fatalf("proof request contained unexpected args: %q", checks[0].Args)
	}
	if b.expected != proof {
		t.Fatal("expected response was not retained locally")
	}
}

func encoded(checks ...readiness.Result) string {
	var out bytes.Buffer
	for _, check := range checks {
		_ = readiness.WriteRecord(&out, check)
	}
	return out.String()
}

func TestStrictBatchResult(t *testing.T) {
	proof := strings.Repeat("b", 64)
	var b Batch
	b.Proof(Proof{"challenge", proof})
	b.Downloader("")
	b.Upstream("proxy", "host")
	pr := readiness.Result{Kind: "proof", Output: []byte(proof + "\n")}
	downloader := readiness.Result{Kind: "downloader"}
	upstream := readiness.Result{Kind: "upstream"}
	wrong := readiness.Result{Kind: "proof", Output: []byte(strings.Repeat("0", 64) + "\n")}
	for _, tc := range []struct {
		name, transcript string
		exit             int
		extra            bool
		want             Failure
	}{
		{"valid", encoded(pr, downloader, upstream), 0, false, Failure{}},
		{"downloader output", encoded(pr, readiness.Result{Kind: "downloader", Output: []byte("diagnostic")}, upstream), 0, false, Failure{Kind: "downloader", Reason: "invalid"}},
		{"upstream output", encoded(pr, downloader, readiness.Result{Kind: "upstream", Output: []byte("diagnostic")}), 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"missing", encoded(pr, downloader), 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"wrong-order", encoded(pr, upstream, downloader), 0, false, Failure{Kind: "downloader", Reason: "invalid"}},
		{"truncated", strings.TrimSuffix(encoded(pr, downloader, upstream), "\n"), 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"noise", "shell startup\n" + encoded(pr, downloader, upstream), 0, false, Failure{Kind: "proof", Reason: "invalid"}},
		{"extra", encoded(pr, downloader, upstream, upstream), 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"overflow", encoded(pr, downloader, upstream), 0, true, Failure{Kind: "upstream", Reason: "invalid"}},
		{"nonzero", encoded(pr, downloader, upstream), 255, false, Failure{Kind: "upstream", Reason: "unavailable"}},
		{"transport-incomplete", encoded(pr), 255, false, Failure{Kind: "downloader", Reason: "transport", Status: 255}},
		{"earlier wrong proof", encoded(wrong, readiness.Result{Kind: "downloader", Exit: 1}), 255, false, Failure{Kind: "proof", Reason: "invalid"}},
		{"wrong proof and extra output", encoded(wrong, downloader, upstream, upstream), 0, false, Failure{Kind: "proof", Reason: "invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluate(b, []byte(tc.transcript), tc.extra, tc.exit); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestRelayOnlyAttachmentBatch(t *testing.T) {
	proof := strings.Repeat("b", 64)
	var b Batch
	b.Proof(Proof{"challenge", proof})
	err := b.Session(Session{Mode: "full", Remote: "/project", Writable: true, Required: []string{"/"}})
	b.Downloader("")
	if err != nil || len(b.checks) != 3 {
		t.Fatalf("batch: %+v, %v", b, err)
	}
	pr := readiness.Result{Kind: "proof", Output: []byte(proof + "\n")}
	session := readiness.Result{Kind: "session", Output: []byte("ok\n")}
	downloader := readiness.Result{Kind: "downloader"}
	if got := evaluate(b, []byte(encoded(pr, session, downloader)), false, 0); got != (Failure{}) {
		t.Fatalf("valid relay attachment refused: %+v", got)
	}
	if got := evaluate(b, []byte(encoded(pr, session, downloader)), false, 255); got != (Failure{Kind: "downloader", Reason: "transport", Status: 255}) {
		t.Fatalf("final transport failure attributed to %+v", got)
	}
	if err := b.Session(Session{Mode: "launch"}); err == nil {
		t.Fatal("launch write probes accepted behind a host-verified proof")
	}
}

func TestFailedCheckRequiresCleanTermination(t *testing.T) {
	var b Batch
	b.Downloader("proxy")
	b.Denial("proxy", "host", "8")
	b.Upstream("proxy", "host")
	download := readiness.Result{Kind: "downloader"}
	refused := readiness.Result{Kind: "denial", Exit: 7}
	timedOut := readiness.Result{Kind: "denial", Exit: 28}
	policy := readiness.Result{Kind: "denial", Output: []byte("200")}
	upstream := readiness.Result{Kind: "upstream"}
	for _, tc := range []struct {
		name, transcript string
		status           int
		overflow         bool
		want             Failure
	}{
		{"terminal refusal", encoded(download, refused), 0, false, Failure{Kind: "denial", Reason: "exit", Status: 7}},
		{"terminal timeout", encoded(download, timedOut), 0, false, Failure{Kind: "denial", Reason: "exit", Status: 28}},
		{"terminal policy failure", encoded(download, policy), 0, false, Failure{Kind: "denial", Reason: "policy"}},
		{"refusal plus SSH error", encoded(download, refused), 255, false, Failure{Kind: "denial", Reason: "transport", Status: 255}},
		{"timeout plus trailing bytes", encoded(download, timedOut) + "extra", 0, false, Failure{Kind: "denial", Reason: "invalid"}},
		{"timeout plus overflow", encoded(download, timedOut), 0, true, Failure{Kind: "denial", Reason: "invalid"}},
		{"refusal plus later record", encoded(download, refused, upstream), 0, false, Failure{Kind: "denial", Reason: "invalid"}},
		{"policy failure plus SSH error", encoded(download, policy), 255, false, Failure{Kind: "denial", Reason: "transport", Status: 255}},
		{"downloader failure plus later record", encoded(readiness.Result{Kind: "downloader", Exit: 1}, refused), 0, false, Failure{Kind: "downloader", Reason: "invalid"}},
		{"downloader diagnostic in record", encoded(readiness.Result{Kind: "downloader", Output: []byte("diagnostic")}, refused), 0, false, Failure{Kind: "downloader", Reason: "invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluate(b, []byte(tc.transcript), tc.overflow, tc.status); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestUpstreamIsAdvisoryAfterDenial(t *testing.T) {
	var b Batch
	b.Downloader("proxy")
	b.Denial("proxy", "host", "8")
	b.Upstream("proxy", "host")
	download := readiness.Result{Kind: "downloader"}
	denial := readiness.Result{Kind: "denial", Output: []byte("403")}
	upstream := readiness.Result{Kind: "upstream"}
	prefix := encoded(download, denial)
	for _, tc := range []struct {
		name, transcript string
		status           int
		overflow         bool
		want             Failure
	}{
		{"valid", prefix + encoded(upstream), 0, false, Failure{}},
		{"upstream exit", prefix + encoded(readiness.Result{Kind: "upstream", Exit: 22}), 0, false, Failure{Kind: "upstream", Reason: "unavailable"}},
		{"upstream transport", prefix, 255, false, Failure{Kind: "upstream", Reason: "unavailable"}},
		{"SSH failed after upstream record", prefix + encoded(upstream), 255, false, Failure{Kind: "upstream", Reason: "unavailable"}},
		{"SSH failed before denial record", encoded(download), 255, false, Failure{Kind: "denial", Reason: "transport", Status: 255}},
		{"missing record", prefix, 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"truncated record", prefix + strings.TrimSuffix(encoded(upstream), "\n"), 255, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"extra record", prefix + encoded(upstream, upstream), 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"unexpected upstream payload", prefix + encoded(readiness.Result{Kind: "upstream", Output: []byte("unexpected")}), 0, false, Failure{Kind: "upstream", Reason: "invalid"}},
		{"overflow", prefix, 255, true, Failure{Kind: "upstream", Reason: "invalid"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := evaluate(b, []byte(tc.transcript), tc.overflow, tc.status); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestReuseReportsWarningsWithReadOnlyChecks(t *testing.T) {
	var b Batch
	err := b.Session(Session{Mode: "reuse", Remote: "/project", Writable: true, Required: []string{"/"}})
	if err != nil || b.label != "reuse" || string(b.checks[0].Args[0]) != "full" {
		t.Fatal(b, err)
	}
}

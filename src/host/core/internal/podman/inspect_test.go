package podman

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type reply struct {
	data string
	err  error
}

type engine struct {
	answers map[string]reply
	calls   []string
	mu      sync.Mutex
}

func (e *engine) Output(_ context.Context, args ...string) ([]byte, error) {
	command := strings.Join(args, " ")
	e.mu.Lock()
	e.calls = append(e.calls, command)
	e.mu.Unlock()
	response, ok := e.answers[command]
	if !ok {
		return nil, errors.New("unexpected engine call: " + command)
	}
	return []byte(response.data), response.err
}

func cliError(t *testing.T, status, diagnostic string) error {
	t.Helper()
	cmd := exec.Command("sh", "-c", "printf '%s' \"$1\" >&2; exit \"$2\"", "sh", diagnostic, status)
	_, err := cmd.Output()
	return err
}

func TestInspectContainerID(t *testing.T) {
	id := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, data     string
		inspect, probe error
		present, fail  bool
	}{
		{"present", `[{"Name":"sandbox","Id":"` + id + `"}]`, nil, nil, true, false},
		{"replacement", `[{"Name":"sandbox","Id":"different"}]`, nil, nil, false, true},
		{"absent", `[]`, cliError(t, "125", "missing"), cliError(t, "1", "missing"), false, false},
		{"failed", `[]`, cliError(t, "125", "failed"), cliError(t, "125", "failed"), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine{answers: map[string]reply{
				"container inspect " + id: {tc.data, tc.inspect},
				"container exists " + id:  {err: tc.probe},
			}}
			c, err := InspectContainerID(t.Context(), &e, id)
			if (c != nil) != tc.present || (err != nil) != tc.fail {
				t.Fatalf("unexpected observation: %+v, %v", c, err)
			}
		})
	}
}

func TestMixedInspection(t *testing.T) {
	absent := cliError(t, "1", "exists: absent\n")
	partial := cliError(t, "125", "inspect: no such container\n")
	failed := cliError(t, "125", "exists: database error\n")
	row := `[{"Name":"kept","Id":"value"}]`
	for _, tc := range []struct {
		name             string
		inspect, missing error
		present, absent  bool
		diagnostics      string
	}{
		{"missing confirmed", partial, absent, true, true, ""},
		{"exit zero partial", nil, absent, true, true, ""},
		{"failed existence", partial, failed, false, false, "exists: database error\ninspect: no such container\n"},
		{"omitted present member with failure", partial, nil, false, false, "inspect: no such container\n"},
		{"omitted present member with success", nil, nil, false, false, ""},
		{"launch or I/O error", errors.New("engine failed"), absent, false, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := engine{answers: map[string]reply{
				"container inspect kept omitted": {row, tc.inspect},
				"container exists omitted":       {err: tc.missing},
			}}
			var diagnostics bytes.Buffer
			got := Inspect(t.Context(), &e, &diagnostics, "container", "kept", "omitted")
			if (got["kept"].Data != nil) != tc.present || (got["omitted"].Error == "") != tc.absent {
				t.Fatalf("unexpected observation: %+v", got)
			}
			want := []string{"container inspect kept omitted", "container exists omitted"}
			if !reflect.DeepEqual(e.calls, want) {
				t.Fatalf("calls %q, want %q", e.calls, want)
			}
			if diagnostics.String() != tc.diagnostics {
				t.Fatalf("diagnostics %q, want %q", diagnostics.String(), tc.diagnostics)
			}
		})
	}
}

func TestPartialFailureWithBothAbsentAndUnconfirmedMembers(t *testing.T) {
	var diagnostics bytes.Buffer
	e := engine{answers: map[string]reply{
		"container inspect kept absent unknown": {`[{"Name":"kept"}]`, cliError(t, "125", "inspect failed\n")},
		"container exists absent":               {err: cliError(t, "1", "absent\n")},
		"container exists unknown":              {err: cliError(t, "125", "existence failed\n")},
	}}
	got := Inspect(t.Context(), &e, &diagnostics, "container", "kept", "absent", "unknown")
	if got["kept"].Error == "" || got["absent"].Error != "" || got["unknown"].Error == "" {
		t.Fatalf("unexpected observation: %+v", got)
	}
	if diagnostics.String() != "existence failed\ninspect failed\n" {
		t.Fatalf("unexpected diagnostics: %q", diagnostics.String())
	}
}

func TestInvalidReportsFailClosed(t *testing.T) {
	for _, data := range []string{"", "null", "[", `[{"Name":"alien"}]`, `[{"Name":"target"},{"name":"target"}]`} {
		e := engine{answers: map[string]reply{"network inspect target": {data, nil}}}
		got := Inspect(t.Context(), &e, io.Discard, "network", "target")["target"]
		if got.Error == "" || got.Data != nil {
			t.Fatalf("%q produced %+v", data, got)
		}
	}
	e := engine{answers: map[string]reply{
		"network inspect target": {`[{"name":"target"}]`, errors.New("engine failed")},
	}}
	if got := Inspect(t.Context(), &e, io.Discard, "network", "target")["target"]; got.Error == "" {
		t.Fatal("accepted a complete report from an unsuccessful inspection")
	}
}

func TestWritableSources(t *testing.T) {
	id := strings.Repeat("a", 64)
	list := `[{"Id":"` + id + `","State":"paused"}]`
	const ps = "ps --all --no-trunc --format json"
	inspect := "container inspect " + id
	mounted := `[{"Id":"` + id + `","Mounts":[{"Type":"bind","Source":"/","RW":true},{"Type":"bind","Source":"/missing","RW":false}]}]`
	failure := errors.New("failed producer")
	for _, tc := range []struct {
		name               string
		containers, mounts reply
		want               bool
	}{
		{"paused", reply{list, nil}, reply{mounted, nil}, true},
		{"ps failure", reply{"[]", failure}, reply{}, false},
		{"inspect failure", reply{list, nil}, reply{mounted, failure}, false},
		{"missing mounts", reply{list, nil}, reply{`[{"Id":"` + id + `"}]`, nil}, false},
		{"missing mode", reply{list, nil}, reply{strings.Replace(mounted, `,"RW":true`, "", 1), nil}, false},
		{"missing source", reply{list, nil}, reply{strings.Replace(mounted, `"Source":"/",`, "", 1), nil}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &engine{answers: map[string]reply{ps: tc.containers, inspect: tc.mounts}}
			got, err := WritableSources(t.Context(), e)
			if (err == nil) != tc.want || tc.want && !reflect.DeepEqual(got, []string{"/"}) {
				t.Fatal(got, err, e.calls)
			}
		})
	}
}

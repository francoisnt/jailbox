// Package podman observes engine state through the PATH-selected Podman CLI.
package podman

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
)

// Engine implementations support concurrent read-only calls.
type Engine interface {
	Output(context.Context, ...string) ([]byte, error)
}

type CLI struct{}

func (CLI) Output(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "podman", args...)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	data, err := cmd.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		exit.Stderr = stderr.Bytes()
	}
	return data, err
}

// WriteDiagnostics relays the CLI's stderr for an error the caller needs to report.
func WriteDiagnostics(w io.Writer, err error) {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		_, _ = w.Write(exit.Stderr)
	}
}

// Observation is present when Data is set, failed when Error is set, and
// confirmed absent when neither is set.
type Observation struct {
	Data  json.RawMessage `json:",omitempty"`
	Error string          `json:",omitempty"`
}

// Inspect uses exact names. Podman can print a partial report before returning
// an error. Each row describes a successful inspection of that member. Trust
// partial reports only when confirmed absence accounts for every omitted row.
func Inspect(ctx context.Context, engine Engine, stderr io.Writer, kind string, names ...string) map[string]Observation {
	return inspect(ctx, engine, stderr, kind, false, names...)
}

// InspectContainerID observes this instance even if its name was reused.
func InspectContainerID(ctx context.Context, engine Engine, id string) (*Container, error) {
	return Decode[Container](inspect(ctx, engine, io.Discard, "container", true, id)[id])
}

func inspect(ctx context.Context, engine Engine, stderr io.Writer, kind string, byID bool, names ...string) map[string]Observation {
	result := make(map[string]Observation, len(names))
	if len(names) == 0 {
		return result
	}
	rows, runErr, parseErr := inspectRows(ctx, engine, kind, byID, names)
	if parseErr != nil {
		WriteDiagnostics(stderr, runErr)
		for _, name := range names {
			result[name] = Observation{Error: parseErr.Error()}
		}
		return result
	}
	var present, missing []string
	for _, name := range names {
		if row, found := rows[name]; found {
			present = append(present, name)
			result[name] = Observation{Data: row}
		} else {
			missing = append(missing, name)
		}
	}
	probes := make([]error, len(missing))
	var group sync.WaitGroup
	for i, name := range missing {
		group.Go(func() {
			_, probes[i] = engine.Output(ctx, kind, "exists", name)
		})
	}
	group.Wait()
	allMissingAbsent := true
	for i, name := range missing {
		err := probes[i]
		var exit *exec.ExitError
		switch {
		case errors.As(err, &exit) && exit.ExitCode() == 1 && ctx.Err() == nil:
			result[name] = Observation{}
		case err == nil:
			allMissingAbsent = false
			result[name] = Observation{Error: "present resource missing from inspection"}
		default:
			allMissingAbsent = false
			WriteDiagnostics(stderr, err)
			result[name] = Observation{Error: fmt.Sprintf("could not confirm absence: %v", err)}
		}
	}

	var exit *exec.ExitError
	var reportErr error
	switch {
	case runErr != nil && !(len(missing) > 0 && allMissingAbsent && ctx.Err() == nil && errors.As(runErr, &exit) && exit.ExitCode() > 0):
		WriteDiagnostics(stderr, runErr)
		reportErr = runErr
	case !allMissingAbsent:
		reportErr = errors.New("could not confirm every missing inspection member")
	}
	if reportErr != nil {
		for _, name := range present {
			result[name] = Observation{Error: reportErr.Error()}
		}
	}
	return result
}

func inspectRows(ctx context.Context, engine Engine, kind string, byID bool, names []string) (map[string]json.RawMessage, error, error) {
	if err := fault.Inspect(kind, names); err != nil {
		return nil, err, nil
	}
	data, runErr := engine.Output(ctx, append([]string{kind, "inspect"}, names...)...)
	var values []json.RawMessage
	if len(data) != 0 || runErr == nil {
		if err := json.Unmarshal(data, &values); err != nil || values == nil {
			return nil, runErr, fmt.Errorf("invalid Podman %s inspection output", kind)
		}
	}
	requested := make(map[string]bool, len(names))
	for _, name := range names {
		requested[name] = true
	}
	rows := make(map[string]json.RawMessage, len(values))
	for _, raw := range values {
		var row struct{ Name, ID string }
		err := json.Unmarshal(raw, &row)
		key := row.Name
		if byID {
			key = row.ID
		}
		if err != nil || !requested[key] {
			return nil, runErr, fmt.Errorf("unexpected or duplicate Podman %s inspection record", kind)
		}
		delete(requested, key)
		rows[key] = raw
	}
	return rows, runErr, nil
}

func Decode[T any](entry Observation) (*T, error) {
	if entry.Error != "" {
		return nil, errors.New(entry.Error)
	}
	if entry.Data == nil {
		return nil, nil
	}
	var value T
	if err := json.Unmarshal(entry.Data, &value); err != nil {
		return nil, err
	}
	return &value, nil
}

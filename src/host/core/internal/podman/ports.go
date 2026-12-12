package podman

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// PublishedPorts includes stopped containers. Their mappings still apply when
// they resume, even though nothing may currently be bound to those host ports.
func PublishedPorts(ctx context.Context, engine Engine, stderr io.Writer) (map[int]bool, error) {
	data, err := engine.Output(ctx, "ps", "-a", "--format", "json")
	if err != nil {
		WriteDiagnostics(stderr, err)
		return nil, fmt.Errorf("could not inspect Podman port publications: %w", err)
	}
	var rows []struct {
		Ports Field[[]struct {
			HostPort int `json:"host_port"`
			Range    int `json:"range"`
		}]
	}
	if err := json.Unmarshal(data, &rows); err != nil || rows == nil {
		return nil, errors.New("invalid Podman port publication report")
	}
	ports := make(map[int]bool)
	for _, row := range rows {
		if !row.Ports.Set {
			return nil, errors.New("missing port mappings in Podman port publication report")
		}
		for _, binding := range row.Ports.Value {
			first, count := binding.HostPort, max(1, binding.Range)
			if first < 1 || first > 65535 || binding.Range < 0 || count > 65536-first {
				return nil, errors.New("invalid host port mapping in Podman port publication report")
			}
			for port := first; port < first+count; port++ {
				ports[port] = true
			}
		}
	}
	return ports, nil
}

package podman

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// WritableSources checks all containers, including paused ones. A checkout
// can be shared across project IDs, state homes and linked worktrees.
func WritableSources(ctx context.Context, engine Engine) ([]string, error) {
	data, err := engine.Output(ctx, "ps", "--all", "--no-trunc", "--format", "json")
	var list []struct{ ID, State string }
	if err != nil || json.Unmarshal(data, &list) != nil || list == nil {
		return nil, errors.New("could not list Podman containers")
	}
	var ids []string
	for _, row := range list {
		switch row.State {
		case "exited", "stopped", "created", "configured":
			continue
		}
		if len(row.ID) != 64 || strings.Trim(row.ID, "0123456789abcdef") != "" {
			return nil, errors.New("invalid Podman container identity")
		}
		ids = append(ids, row.ID)
	}
	var sources []string
	for _, observation := range inspect(ctx, engine, io.Discard, "container", true, ids...) {
		c, err := Decode[Container](observation)
		if err == nil && c == nil {
			continue // Inspect confirmed disappearance by ID.
		}
		if err != nil || c.Mounts == nil {
			return nil, errors.New("could not inspect Podman mounts")
		}
		for _, m := range c.Mounts {
			if m.Type == "tmpfs" || m.RW != nil && !*m.RW {
				continue
			}
			if m.RW == nil || m.Source == nil || !filepath.IsAbs(*m.Source) || strings.ContainsRune(*m.Source, '\uFFFD') {
				return nil, errors.New("unknown writable Podman mount")
			}
			path, err := filepath.EvalSymlinks(*m.Source)
			// A managed volume can live inside the Podman VM. Keep its
			// absolute path for overlap checks even when it is absent locally.
			if m.Type == "volume" && os.IsNotExist(err) && filepath.Clean(*m.Source) == *m.Source {
				path = *m.Source
			} else if err != nil || path != *m.Source {
				return nil, errors.New("could not resolve writable Podman mount")
			}
			sources = append(sources, path)
		}
	}
	return sources, nil
}

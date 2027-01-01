package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestLaunchSequence(t *testing.T) {
	for _, mode := range []string{"headless", "code", "codium"} {
		t.Run(mode, func(t *testing.T) {
			project := t.TempDir()
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			failure := errors.New("child failed")
			for _, fail := range []string{"up", "connection-info", "malformed", ""} {
				var calls []string
				var out strings.Builder
				invoke := func(w io.Writer, args ...string) error {
					command := strings.Join(args, " ")
					calls = append(calls, command)
					if command == "connection-info" && fail != "malformed" {
						fmt.Fprintf(w, "ssh_config\t/config\x00ssh_host\thost\x00remote_path\t/project\x00project_id\t%s\x00proxy_url\t\x00git_relay\thold\x00ephemeral_home\ttrue\x00", projectID(project))
					}
					if command == fail {
						return failure
					}
					return nil
				}
				_, err := launch(project, mode, policy{}, nil, invoke, &out)
				want := "up connection-info"
				if fail == "up" {
					want = "up"
				}
				if strings.Join(calls, " ") != want {
					t.Fatal(calls)
				}
				saved, readErr := rememberedMode(project)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if fail != "" {
					if err == nil || (fail != "malformed" && err != failure) || saved != "" || out.Len() != 0 {
						t.Fatal(fail, err, saved, out.String())
					}
				} else if err != nil || saved != mode || !strings.Contains(out.String(), "Home is ephemeral") || !strings.Contains(out.String(), "independent Git clone") || !strings.Contains(out.String(), "/portal") || !strings.Contains(out.String(), "jailbox portal") {
					t.Fatal(err, saved, out.String())
				}
			}
		})
	}
}

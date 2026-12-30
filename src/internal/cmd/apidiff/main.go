// Command apidiff compares the declarations at two exact release commits.
// The header binds the comparison to its commits. Remaining lines are Markdown.
package main

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"

	"github.com/francoisnt/jailbox/internal/configapi"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) != 4 {
		log.Fatal("usage: apidiff ROOT PREVIOUS TARGET")
	}
	if err := os.Chdir(os.Args[1]); err != nil {
		log.Fatal(err)
	}
	target, err := at(os.Args[3])
	if err != nil {
		log.Fatal(err)
	}
	if os.Args[2] == "" {
		fmt.Printf("initial %s..%s\n", os.Args[2], target.Revision)
		return
	}
	previous, err := at(os.Args[2])
	if err != nil {
		log.Fatal(err)
	}
	changes := compare(previous, target)
	fmt.Printf("%s %s..%s\n", changes.level(), os.Args[2], target.Revision)
	for _, line := range changes.lines {
		fmt.Println(line)
	}
}

func run(cmd *exec.Cmd) ([]byte, error) {
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", cmd.Args[0], err)
	}
	return data, nil
}

func at(commit string) (configapi.Surface, error) {
	var s configapi.Surface
	if ok, _ := regexp.MatchString("^[0-9a-f]{40}$", commit); !ok {
		return s, fmt.Errorf("expected full commit ID")
	}
	const pkg = "src/internal/configapi"
	data, err := run(exec.Command("git", "archive", "--format=tar", commit, "--", "src/go.mod", pkg))
	if err != nil {
		return s, err
	}
	dir, err := os.MkdirTemp("", "jailbox-api-")
	if err != nil {
		return s, err
	}
	defer os.RemoveAll(dir)
	archive := tar.NewReader(bytes.NewReader(data))
	header, err := archive.Next()
	if err != nil || header.Typeflag != tar.TypeXGlobalHeader || header.PAXRecords["comment"] != commit {
		return s, fmt.Errorf("missing or wrong archive revision for %s", commit)
	}
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return s, err
		}
		if h.Typeflag == tar.TypeDir {
			continue
		}
		if h.Typeflag != tar.TypeReg || !filepath.IsLocal(h.Name) {
			return s, fmt.Errorf("unexpected archive entry %q", h.Name)
		}
		path := filepath.Join(dir, h.Name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return s, err
		}
		content, err := io.ReadAll(archive)
		if err != nil {
			return s, err
		}
		if err := os.WriteFile(path, content, 0600); err != nil {
			return s, err
		}
	}
	cmd := exec.Command("go", "run", "-buildvcs=false", "-mod=readonly", "-ldflags=-X main.revision="+commit, "./internal/configapi/cmd/print")
	cmd.Dir = filepath.Join(dir, "src")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off", "CGO_ENABLED=0", "GOPROXY=off")
	raw, err := run(cmd)
	if err != nil {
		return s, err
	}
	return decode(raw, commit)
}

func decode(raw []byte, commit string) (configapi.Surface, error) {
	var s configapi.Surface
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	if s.Revision != commit {
		return s, fmt.Errorf("expected declarations for %s, got %q", commit, s.Revision)
	}
	return s, s.Validate()
}

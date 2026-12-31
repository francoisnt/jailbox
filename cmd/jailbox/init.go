package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/francoisnt/jailbox/internal/hostinputs"
)

//go:embed jailbox.conf.template _assets/Containerfile.template
var templates embed.FS

func initialize(ctx context.Context, project string) error {
	names := []string{"jailbox.conf"}
	if _, err := os.Lstat(filepath.Join(project, names[0])); !os.IsNotExist(err) {
		return errors.New("jailbox.conf already exists; refusing to overwrite it")
	}
	for _, candidate := range []string{"Containerfile", "Dockerfile", ".devcontainer/Containerfile", ".devcontainer/Dockerfile"} {
		if _, err := os.Lstat(filepath.Join(project, candidate)); err == nil {
			return publishTemplates(ctx, project, names)
		} else if !os.IsNotExist(err) && !errors.Is(err, syscall.ENOTDIR) {
			return err
		}
	}
	return publishTemplates(ctx, project, append(names, "Containerfile"))
}

// Link complete private files without replacing an existing destination.
// On failure only undo links that still name our own files.
func publishTemplates(ctx context.Context, project string, names []string) (result error) {
	type staged struct{ temp, dest string }
	var files []staged
	defer func() {
		for _, file := range files {
			result = errors.Join(result, os.Remove(file.temp))
		}
	}()
	for _, name := range names {
		path := name + ".template"
		if name == "Containerfile" {
			path = "_assets/" + path
		}
		data, err := templates.ReadFile(path)
		if err != nil {
			return err
		}
		if name == "jailbox.conf" {
			for _, candidate := range []string{".env", "AGENTS.md", "CLAUDE.md", ".github/workflows"} {
				if _, err := os.Stat(filepath.Join(project, candidate)); err == nil {
					data = append(data, "# "+candidate+"\n"...)
				}
			}
		}
		f, err := os.CreateTemp(project, "."+name+".tmp.*")
		if err != nil {
			return err
		}
		files = append(files, staged{f.Name(), filepath.Join(project, name)})
		_, err = f.Write(data)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.Link(file.temp, file.dest); err != nil {
			return fmt.Errorf("could not publish %s: %w", file.dest, err)
		}
		defer func() {
			if result == nil {
				return
			}
			temp, e := os.Lstat(file.temp)
			current, err := os.Lstat(file.dest)
			if e == nil && err == nil && os.SameFile(temp, current) {
				result = errors.Join(result, os.Remove(file.dest))
			}
		}()
	}
	for _, name := range names {
		if _, err := fmt.Println("Created", name); err != nil {
			return err
		}
	}
	if _, err := fmt.Println("Launch requires a Git checkout with a commit on the current branch. Starting without Git?", hostinputs.GitSetup); err != nil {
		return err
	}
	return ctx.Err()
}

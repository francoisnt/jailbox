package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/francoisnt/jailbox/internal/configapi"
)

func portalPath(cmd *exec.Cmd) (string, error) {
	cmd.Stdout = nil
	data, err := cmd.Output()
	if err != nil {
		return "", err
	}
	path, ok := strings.CutSuffix(string(data), "\n")
	if !ok || !filepath.IsAbs(path) || control.MatchString(path) {
		return "", errors.New("invalid portal path from jailcore")
	}
	return path, nil
}

func portalWarning(cmd *exec.Cmd) (string, error) {
	cmd.Stderr = nil
	path, err := portalPath(cmd)
	if exit, ok := err.(*exec.ExitError); ok {
		if exit.ExitCode() == configapi.NoPortal {
			return "Delete any portal at this project's path.", nil
		}
		return "", fmt.Errorf("cannot check the portal before cleanup: %s", strings.TrimSpace(string(exit.Stderr)))
	}
	if err != nil {
		return "", err
	}
	filled, err := portalHasFiles(path)
	if errors.Is(err, os.ErrPermission) {
		return fmt.Sprintf("Cannot list the portal. Delete everything in %s.", path), nil
	}
	if err != nil {
		return "", fmt.Errorf("cannot check the portal before cleanup: %w", err)
	}
	if filled {
		return fmt.Sprintf("The portal contains files. Delete everything in %s.", path), nil
	}
	return "Delete the portal and all its contents.", nil
}

func openPortal(ctx context.Context, cmd *exec.Cmd) error {
	path, err := portalPath(cmd)
	if err != nil {
		return err
	}
	if _, err = fmt.Println(path); err != nil {
		return err
	}
	program := "xdg-open"
	if runtime.GOOS == "darwin" {
		program = "open"
	} else if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}
	if err := exec.CommandContext(ctx, program, path).Run(); err != nil {
		fmt.Fprintln(os.Stderr, "Could not open the portal in a file manager:", err)
	}
	return nil
}

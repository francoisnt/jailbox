//go:build darwin || linux

package main

import (
	"errors"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"os"
	"syscall"
)

func privatePath(path string, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode() == mode && info.Sys().(*syscall.Stat_t).Uid == uint32(os.Getuid())
}

func openRegular(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("expected regular file")
	}
	return f, nil
}

func setupPair(project, provider, recipient string) (string, error) {
	return hostinputs.SetupPair(project, hostinputs.SetupScripts{Provider: provider, Recipient: recipient}, hostinputs.SetupScripts{})
}

func portalHasFiles(path string) (bool, error) { return hostinputs.HasEntries(path) }

package main

import (
	"errors"
	"os"
)

// Windows is a compilation target only. Fail closed without Unix file checks.
var unsupported = errors.New("jailbox requires Linux or macOS")

func privatePath(string, os.FileMode) bool             { return false }
func openRegular(string) (*os.File, error)             { return nil, unsupported }
func setupPair(string, string, string) (string, error) { return "", unsupported }

func portalHasFiles(path string) (bool, error) { return false, unsupported }

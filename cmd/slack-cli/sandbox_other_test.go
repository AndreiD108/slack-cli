//go:build !(linux && amd64)

package main

import (
	"errors"
	"runtime"
)

func applyHelpSandbox() error {
	return errors.New("help sandbox is implemented for linux/amd64 only, not " + runtime.GOOS + "/" + runtime.GOARCH)
}

var violations = map[string]func(){}

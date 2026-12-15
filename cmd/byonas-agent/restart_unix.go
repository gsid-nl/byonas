//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

// restart starts the new version of the agent in this process, so the
// service manager keeps watching the same process.
func restart() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}

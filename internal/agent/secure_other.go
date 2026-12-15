//go:build !windows

package agent

import "os"

// secureDir: elsewhere the folder's mode (0700) keeps others out.
func secureDir(string) error { return nil }

// openDir lets every user read dir, where status.json is.
func openDir(dir string) error { return os.Chmod(dir, 0o755) }

//go:build !windows

package agent

// secureDir: elsewhere the folder's mode (0700) keeps others out.
func secureDir(string) error { return nil }

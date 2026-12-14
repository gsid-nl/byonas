//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOwnLikeParent(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "home")
	target := filepath.Join(parent, "restored")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	os.Chmod(parent, 0o750)
	if err := ownLikeParent(target); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(target); fi.Mode().Perm() != 0o750 {
		t.Errorf("mode %v, want the parent's 0750", fi.Mode().Perm())
	}
}

package atomicfile

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func check(t *testing.T, file, want string, mode os.FileMode) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil || string(b) != want {
		t.Errorf("%q %v, want %q", b, err, want)
	}
	if fi, err := os.Stat(file); err != nil || fi.Mode().Perm() != mode {
		t.Errorf("mode %v, want %v", fi.Mode(), mode)
	}
	if l, _ := os.ReadDir(filepath.Dir(file)); len(l) != 1 {
		t.Errorf("left behind: %v", l)
	}
}

func TestWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := Write(file, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(t, file, "one", 0o600)
	if err := WriteKeep(file, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(t, file, "two", 0o600)
	if err := Write(file, []byte("three"), 0o644); err != nil {
		t.Fatal(err)
	}
	check(t, file, "three", 0o644)
}

// TestWriteNoRoom: a write that fails half way, as on a full disk, leaves
// the old file as it was. Here the process may not make files over 4 KiB.
func TestWriteNoRoom(t *testing.T) {
	file := filepath.Join(t.TempDir(), "f")
	if err := Write(file, []byte("the old one"), 0o600); err != nil {
		t.Fatal(err)
	}
	var was syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &was); err != nil {
		t.Skip(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 4096, Max: was.Max}); err != nil {
		t.Skip(err)
	}
	err := Write(file, bytes.Repeat([]byte("x"), 10_000), 0o600)
	syscall.Setrlimit(syscall.RLIMIT_FSIZE, &was)
	if err == nil {
		t.Error("no error")
	}
	check(t, file, "the old one", 0o600)
}

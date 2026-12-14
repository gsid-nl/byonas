//go:build linux

package foldersync

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// waitFor says whether ch gets something within a second.
func waitFor[T any](ch <-chan T) bool {
	select {
	case <-ch:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// drain empties ch, after events have had a moment to come in.
func drain[T any](ch <-chan T) {
	time.Sleep(50 * time.Millisecond)
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// TestWatch: changes in the folder and in new folders in it are seen; the
// temporary files and the trash are not; the folder going ends the watch.
func TestWatch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sync")
	os.Mkdir(dir, 0o755)
	ch := make(chan struct{}, 100)
	done, err := Watch(context.Background(), dir, func() { ch <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("a"), 0o644)
	if !waitFor(ch) {
		t.Fatal("a new file is not seen")
	}
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	waitFor(ch)
	drain(ch)
	os.WriteFile(filepath.Join(dir, "sub", "b.txt"), []byte("b"), 0o644)
	if !waitFor(ch) {
		t.Fatal("a file in a new folder is not seen")
	}
	drain(ch)
	os.WriteFile(filepath.Join(dir, "sub", tmpPrefix+"x"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, TrashDir, "2026-12-14"), 0o755)
	os.WriteFile(filepath.Join(dir, TrashDir, "c.txt"), []byte("c"), 0o644)
	if waitFor(ch) {
		t.Fatal("a temporary file or the trash counts as a change")
	}
	os.RemoveAll(dir)
	select {
	case err := <-done:
		if err == nil {
			t.Error("the folder went, the watch ends without saying why")
		}
	case <-time.After(time.Second):
		t.Fatal("the watch goes on without its folder")
	}
}

// TestWatchStops: the watch ends quietly with its context.
func TestWatchStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done, err := Watch(ctx, t.TempDir(), func() {})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(time.Second):
		t.Fatal("the watch does not stop")
	}
	if _, err := Watch(ctx, filepath.Join(t.TempDir(), "none"), func() {}); err == nil {
		t.Error("a missing folder is watched")
	}
}

// TestNASWatch: a change in a synced folder on the NAS bumps its Changed
// and reaches foldersync.watch.
func TestNASWatch(t *testing.T) {
	s, folder := testStore(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.watchAll(ctx)
	list, _ := s.Syncs("pc")
	if !list[0].Watched || list[0].Changed != 0 {
		t.Fatalf("after watchAll: %+v", list[0])
	}
	_, body, _ := s.HandleWatch(ctx, nil)
	defer body.Close()
	lines := make(chan Change, 10)
	go func() {
		sc := bufio.NewScanner(body)
		for sc.Scan() {
			var c Change
			if json.Unmarshal(sc.Bytes(), &c) == nil {
				lines <- c
			}
		}
	}()
	os.WriteFile(filepath.Join(folder, "a.txt"), []byte("a"), 0o644)
	select {
	case c := <-lines:
		if c != (Change{Machine: "pc", ID: "s1", Changed: 1}) {
			t.Errorf("change: %+v", c)
		}
	case <-time.After(Quiet + 2*time.Second):
		t.Fatal("no change came")
	}
	if list, _ = s.Syncs("pc"); list[0].Changed != 1 {
		t.Errorf("Changed is %d", list[0].Changed)
	}
}

package foldersync

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func f(size, mtime int64, hash string) Entry {
	return Entry{Kind: File, Size: size, MTime: mtime, Hash: hash}
}

var d = Entry{Kind: Dir}

func ptr(e Entry) *Entry { return &e }

// TestDecide: every combination of a path on the machine, on the NAS and
// in the archive.
func TestDecide(t *testing.T) {
	old := f(10, 100, "aa")
	arch := &Pair{Local: old, Remote: f(10, 90, "aa")} // the NAS keeps its own time
	newL, newR := ptr(f(11, 200, "bb")), ptr(f(12, 300, "cc"))
	for _, c := range []struct {
		name string
		l, r *Entry
		a    *Pair
		want string
	}{
		{"nothing anywhere", nil, nil, nil, "-"},
		{"new on the machine", newL, nil, nil, "upload"},
		{"new on the NAS", nil, newR, nil, "download"},
		{"new on both, same content", ptr(f(5, 1, "x")), ptr(f(5, 2, "x")), nil, "record"},
		{"new on both, no hashes yet", ptr(f(5, 1, "")), ptr(f(5, 2, "")), nil, "compare"},
		{"new on both, different", newL, newR, nil, "conflict"},
		{"new folder on both", ptr(d), ptr(d), nil, "record"},
		{"file here, folder there", ptr(f(1, 1, "")), ptr(d), nil, "conflict"},
		{"unchanged", ptr(old), ptr(f(10, 90, "aa")), arch, "-"},
		{"changed on the machine", newL, ptr(f(10, 90, "aa")), arch, "upload"},
		{"changed on the NAS", ptr(old), newR, arch, "download"},
		{"deleted on the machine", nil, ptr(f(10, 90, "aa")), arch, "delete-remote"},
		{"deleted on the NAS", ptr(old), nil, arch, "delete-local"},
		{"deleted on both", nil, nil, arch, "forget"},
		{"deleted here, changed there: the change wins", nil, newR, arch, "download"},
		{"changed here, deleted there: the change wins", newL, nil, arch, "upload"},
		{"changed on both, differently", newL, newR, arch, "conflict"},
		{"changed on both, to the same", ptr(f(7, 5, "z")), ptr(f(7, 6, "z")), arch, "record"},
		{"changed on both, same size, no hashes", ptr(f(7, 5, "")), ptr(f(7, 6, "")), arch, "compare"},
		{"only the hash differs: not a change", ptr(f(10, 100, "")), ptr(f(10, 90, "")), arch, "-"},
		{"a folder's time does not count", ptr(Entry{Kind: Dir, MTime: 5}), ptr(d), &Pair{Local: d, Remote: d}, "-"},
	} {
		op, ok := Decide(c.l, c.r, c.a)
		got := "-"
		if ok {
			got = op.String()
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func show(acts []Action) string {
	var s []string
	for _, a := range acts {
		s = append(s, a.Op.String()+" "+a.Path)
	}
	return strings.Join(s, "; ")
}

// TestPlanOrder: folders first, top down; then files; deletes last, the
// deepest first; what lies in a deleted folder goes with it.
func TestPlanOrder(t *testing.T) {
	local := map[string]Entry{"a": d, "a/b": d, "a/b/new.txt": f(1, 1, ""), "keep.txt": f(2, 2, "")}
	remote := map[string]Entry{"keep.txt": f(2, 2, ""), "gone": d, "gone/x": f(1, 1, ""), "gone/sub": d, "gone/sub/y": f(1, 1, ""), "z.txt": f(3, 3, "")}
	archive := map[string]Pair{
		"keep.txt":   {f(2, 2, ""), f(2, 2, "")},
		"gone":       {d, d},
		"gone/x":     {f(1, 1, ""), f(1, 1, "")},
		"gone/sub":   {d, d},
		"gone/sub/y": {f(1, 1, ""), f(1, 1, "")},
		"z.txt":      {f(3, 3, ""), f(3, 3, "")},
	}
	got := show(Plan(local, remote, archive))
	want := "upload a; upload a/b; upload a/b/new.txt; delete-remote z.txt; delete-remote gone"
	if got != want {
		t.Errorf("plan = %s\nwant   %s", got, want)
	}
	if n := Deletes(Plan(local, remote, archive), local, remote); n != 5 {
		t.Errorf("deletes = %d, want 5 (z.txt, gone and its 3)", n)
	}
}

// TestPlanKeepsFolder: a folder deleted on the machine while a file in it
// changed on the NAS is made again, with that file; the rest goes.
func TestPlanKeepsFolder(t *testing.T) {
	local := map[string]Entry{}
	remote := map[string]Entry{"docs": d, "docs/old.txt": f(1, 1, ""), "docs/edited.txt": f(9, 9, "")}
	archive := map[string]Pair{
		"docs":            {d, d},
		"docs/old.txt":    {f(1, 1, ""), f(1, 1, "")},
		"docs/edited.txt": {f(2, 2, ""), f(2, 2, "")},
	}
	got := show(Plan(local, remote, archive))
	want := "download docs; download docs/edited.txt; delete-remote docs/old.txt"
	if got != want {
		t.Errorf("plan = %s\nwant   %s", got, want)
	}
}

// TestFirstRound: no archive: everything from both sides comes together,
// nothing is deleted.
func TestFirstRound(t *testing.T) {
	local := map[string]Entry{"a.txt": f(1, 1, ""), "both.txt": f(5, 1, "h")}
	remote := map[string]Entry{"b.txt": f(1, 1, ""), "both.txt": f(5, 9, "h")}
	got := show(Plan(local, remote, nil))
	if got != "upload a.txt; download b.txt; record both.txt" {
		t.Errorf("plan = %s", got)
	}
}

func TestTooManyDeletes(t *testing.T) {
	for _, c := range []struct {
		deletes, synced int
		want            bool
	}{
		{10, 12, false},  // a small folder emptied: fine
		{50, 120, false}, // under half
		{60, 100, true},  // over half
		{1001, 100000, true},
		{0, 0, false},
	} {
		if got := TooManyDeletes(c.deletes, c.synced); got != c.want {
			t.Errorf("TooManyDeletes(%d, %d) = %v", c.deletes, c.synced, got)
		}
	}
}

func TestConflictName(t *testing.T) {
	at := time.Date(2026, 12, 14, 17, 30, 0, 0, time.UTC)
	for in, want := range map[string]string{
		"docs/report.pdf":  "docs/report (conflict werkstation 2026-12-14 1730).pdf",
		"notes":            "notes (conflict werkstation 2026-12-14 1730)",
		".bashrc":          ".bashrc (conflict werkstation 2026-12-14 1730)",
		"a/archive.tar.gz": "a/archive.tar (conflict werkstation 2026-12-14 1730).gz",
	} {
		if got := ConflictName(in, "werkstation", at); got != want {
			t.Errorf("ConflictName(%q) = %q", in, got)
		}
	}
}

func ExampleDecide() {
	op, _ := Decide(nil, &Entry{Kind: File, Size: 3, MTime: 2}, &Pair{Local: Entry{Size: 1}, Remote: Entry{Size: 1}})
	fmt.Println(op)
	// Output: download
}

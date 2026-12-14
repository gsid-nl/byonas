// Package foldersync keeps a folder on a machine and a folder on the NAS
// the same, both ways. The agent drives it: each round it compares what is
// on the machine, what is on the NAS and what both were after the last
// round (the archive), path by path, and plans what to copy or delete.
//
// The rules, in order of importance: nothing is lost. A change wins over a
// delete; when both sides changed a file, both versions are kept; a delete
// moves the file to a trash, never removes it; a round that would delete
// much more than usual stops and asks first.
package foldersync

import (
	"path"
	"slices"
	"strings"
	"time"
)

// Kind is what a path is.
type Kind uint8

const (
	File Kind = iota
	Dir
)

// Entry is a path as one side has it. MTime is in nanoseconds since 1970;
// Hash is the sha256 of a file's content, "" when not computed.
type Entry struct {
	Kind  Kind   `json:"kind"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
	Hash  string `json:"hash,omitempty"`
}

// Pair is a path as both sides had it after the last round. Each side
// keeps its own: the NAS may store times less precisely than the machine.
type Pair struct {
	Local  Entry `json:"local"`
	Remote Entry `json:"remote"`
}

// Op is what a round does with a path.
type Op uint8

const (
	// Record: both sides are the same; the archive takes them.
	Record Op = iota
	// Upload: the machine's version goes to the NAS (a folder: made there).
	Upload
	// Download: the NAS's version comes to the machine.
	Download
	// DeleteRemote: deleted on the machine, unchanged on the NAS: the
	// NAS's copy goes to its trash.
	DeleteRemote
	// DeleteLocal: the other way round.
	DeleteLocal
	// Conflict: both sides changed it differently. The machine's version
	// is renamed (ConflictName) and goes up next round as a new file; the
	// NAS's version takes the name.
	Conflict
	// Forget: gone on both sides; the archive drops it.
	Forget
	// Compare: both sides have a file of the same size that changed: the
	// hashes decide between Record and Conflict (Decide again with them).
	Compare
)

var opNames = [...]string{"record", "upload", "download", "delete-remote", "delete-local", "conflict", "forget", "compare"}

func (o Op) String() string { return opNames[o] }

// Action is one step of a round.
type Action struct {
	Path   string
	Op     Op
	Local  *Entry // nil: not on the machine
	Remote *Entry // nil: not on the NAS
}

// changed says whether a side's entry differs from what the archive has
// for that side. A folder's time does not count: it changes with every
// file in it.
func changed(cur *Entry, was Entry) bool {
	if cur == nil || cur.Kind != was.Kind {
		return true
	}
	return cur.Kind == File && (cur.Size != was.Size || cur.MTime != was.MTime)
}

// same compares two files by content: Record when their hashes match,
// Compare when a hash is missing, Conflict when they differ.
func same(l, r *Entry) Op {
	if l.Kind == Dir && r.Kind == Dir {
		return Record
	}
	if l.Kind != r.Kind || l.Size != r.Size {
		return Conflict
	}
	if l.Hash == "" || r.Hash == "" {
		return Compare
	}
	if l.Hash == r.Hash {
		return Record
	}
	return Conflict
}

// Decide plans one path: its entry on the machine and on the NAS (nil when
// it is not there) and in the archive (nil when the last round did not
// have it). ok is false when there is nothing to do.
func Decide(l, r *Entry, a *Pair) (op Op, ok bool) {
	if a == nil {
		switch {
		case l == nil && r == nil:
			return 0, false
		case r == nil:
			return Upload, true
		case l == nil:
			return Download, true
		}
		return same(l, r), true
	}
	lc, rc := changed(l, a.Local), changed(r, a.Remote)
	switch {
	case !lc && !rc:
		return 0, false
	case lc && !rc:
		if l == nil {
			return DeleteRemote, true
		}
		return Upload, true
	case !lc && rc:
		if r == nil {
			return DeleteLocal, true
		}
		return Download, true
	}
	// Both changed.
	switch {
	case l == nil && r == nil:
		return Forget, true
	case l == nil:
		return Download, true // a change wins over a delete
	case r == nil:
		return Upload, true
	}
	return same(l, r), true
}

// Plan plans a round: what is on the machine, on the NAS and in the
// archive, by path (slash-separated, relative to the synced folder). The
// actions come in the order to run them: folders made top down, then the
// files, then deletes bottom up.
func Plan(local, remote map[string]Entry, archive map[string]Pair) []Action {
	paths := map[string]bool{}
	for p := range local {
		paths[p] = true
	}
	for p := range remote {
		paths[p] = true
	}
	for p := range archive {
		paths[p] = true
	}
	acts := map[string]*Action{}
	for p := range paths {
		var l, r *Entry
		var a *Pair
		if e, ok := local[p]; ok {
			l = &e
		}
		if e, ok := remote[p]; ok {
			r = &e
		}
		if e, ok := archive[p]; ok {
			a = &e
		}
		if op, ok := Decide(l, r, a); ok {
			acts[p] = &Action{Path: p, Op: op, Local: l, Remote: r}
		}
	}
	keepFolders(acts)

	out := make([]Action, 0, len(acts))
	for _, a := range acts {
		out = append(out, *a)
	}
	slices.SortFunc(out, func(x, y Action) int {
		if d := phase(x) - phase(y); d != 0 {
			return d
		}
		if phase(x) == 2 {
			return strings.Compare(y.Path, x.Path) // deletes: deepest first
		}
		return strings.Compare(x.Path, y.Path)
	})
	return out
}

// keepFolders: a folder deleted on one side still holds what the other
// side changed or added in it; then it is made again instead of deleted.
func keepFolders(acts map[string]*Action) {
	for _, a := range acts {
		if a.Op != DeleteRemote && a.Op != DeleteLocal {
			continue
		}
		e := a.Remote
		if a.Op == DeleteLocal {
			e = a.Local
		}
		if e == nil || e.Kind != Dir {
			continue
		}
		for p, b := range acts {
			if !strings.HasPrefix(p, a.Path+"/") || b.Op == DeleteRemote || b.Op == DeleteLocal || b.Op == Forget {
				continue
			}
			// Something under it stays: the folder is made again on the
			// side that deleted it.
			if a.Op == DeleteRemote {
				a.Op = Download
			} else {
				a.Op = Upload
			}
			break
		}
	}
	// A folder deleted with its files: the files go with it, to the trash.
	for p, a := range acts {
		if a.Op != DeleteRemote && a.Op != DeleteLocal {
			continue
		}
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			if d, ok := acts[dir]; ok && d.Op == a.Op {
				delete(acts, p)
				break
			}
		}
	}
}

// phase orders a round: 0 folders made, 1 files and the rest, 2 deletes.
func phase(a Action) int {
	switch a.Op {
	case DeleteRemote, DeleteLocal:
		return 2
	case Upload:
		if a.Local != nil && a.Local.Kind == Dir {
			return 0
		}
	case Download:
		if a.Remote != nil && a.Remote.Kind == Dir {
			return 0
		}
	}
	return 1
}

// Deletes counts the files and folders a round moves to a trash, the ones
// inside a deleted folder included.
func Deletes(acts []Action, local, remote map[string]Entry) int {
	n := 0
	for _, a := range acts {
		var side map[string]Entry
		switch a.Op {
		case DeleteRemote:
			side = remote
		case DeleteLocal:
			side = local
		default:
			continue
		}
		n++
		for p := range side {
			if strings.HasPrefix(p, a.Path+"/") {
				n++
			}
		}
	}
	return n
}

// TooManyDeletes says whether a round deletes so much that byonas asks
// first: more than half of what was synced, from 50 paths up, or more than
// 1000. An emptied or unmounted folder looks like that.
func TooManyDeletes(deletes, synced int) bool {
	return deletes > 1000 || (deletes >= 50 && deletes*2 > synced)
}

// ConflictName is the name the machine's version of a conflicting file
// gets: report (conflict werkstation 2026-12-14 1730).pdf, next to it.
func ConflictName(p, host string, t time.Time) string {
	dir, base := path.Split(p)
	ext := path.Ext(base)
	if ext == base || len(ext) > 12 || strings.ContainsAny(ext, " ") {
		ext = "" // .bashrc, or no extension
	}
	stem := strings.TrimSuffix(base, ext)
	return dir + stem + " (conflict " + host + " " + t.Format("2006-01-02 1504") + ")" + ext
}

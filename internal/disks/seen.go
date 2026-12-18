package disks

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/gsid-nl/byonas/internal/atomicfile"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
)

// Known is what byonas saw of a disk of a pool while it was connected: once
// it is taken out, or fails, zpool knows it only by its guid and a path
// (by-partuuid, for a pool TrueNAS made, says nothing about the disk). With
// this the panel still says which disk it was, and goes on with replacing
// it.
type Known struct {
	Name   string `json:"name"` // sda, as it was then
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	Size   uint64 `json:"size"`
	Pool   string `json:"pool"`
	Role   string `json:"role,omitempty"` // as Use.Role: mirror-0, cache, spares, ...
	// Out: a cache or spare disk that was taken out of its pool to be
	// replaced (zpool remove). It is no longer in the pool, so only this
	// says that a new one is still to be added in its place.
	Out bool `json:"out,omitempty"`
}

// Seen keeps Known per vdev guid in a file, so that it is still there after
// a restart, also of the NAS with the disk taken out.
type Seen struct {
	mu    sync.Mutex
	file  string
	m     map[string]Known
	dirty bool // the last save failed: the next Note tries again
}

// NewSeen reads what was seen before from file; a file that is not there
// yet is no error.
func NewSeen(file string) *Seen {
	s := &Seen{file: file, m: map[string]Known{}}
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &s.m)
	}
	return s
}

// SeenFile is where byonasd keeps it.
var SeenFile = filepath.Join(statedir.Dir, "disks-seen.json")

// Note remembers every disk of an imported pool in disks, and writes the
// file when that changed anything.
func (s *Seen) Note(disks []Disk) {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, d := range disks {
		for _, u := range d.UsedBy {
			if u.Kind != "pool" || !u.Imported || u.GUID == "" {
				continue
			}
			k := Known{Name: d.Name, Model: d.Model, Serial: d.Serial, Size: d.Size, Pool: u.Name, Role: u.Role}
			if s.m[u.GUID] != k {
				s.m[u.GUID] = k
				changed = true
			}
		}
	}
	if changed || s.dirty {
		s.save()
	}
}

// Set stores what is known of guid, such as a cache or spare disk taken
// out of its pool to be replaced (Out).
func (s *Seen) Set(guid string, k Known) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[guid] = k
	s.save()
}

// Forget drops guid: a disk that is replaced, or will not be.
func (s *Seen) Forget(guid string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[guid]; ok {
		delete(s.m, guid)
		s.save()
	}
}

// Get returns what is known of guid.
func (s *Seen) Get(guid string) (Known, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k, ok := s.m[guid]
	return k, ok
}

// All returns a copy of everything known, by guid.
func (s *Seen) All() map[string]Known {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]Known, len(s.m))
	for g, k := range s.m {
		out[g] = k
	}
	return out
}

// save writes the file. A failure is not worth failing a listing for: the
// next Note tries again.
func (s *Seen) save() {
	b, err := json.MarshalIndent(s.m, "", "  ")
	if err == nil {
		err = atomicfile.Write(s.file, b, 0o644)
	}
	s.dirty = err != nil
}

// HandleSeen is disks.seen: every disk of a pool byonas saw, by vdev guid.
func (a *Actions) HandleSeen(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := rpc.DecodeArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	if a.Seen == nil {
		return map[string]Known{}, nil
	}
	return a.Seen.All(), nil
}

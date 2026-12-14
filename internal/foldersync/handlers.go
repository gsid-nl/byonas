package foldersync

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// The byonasd actions of folder sync. byonas-web names the machine from
// the agent's token; a sync answers only to its own machine.

// SyncsArgs are the arguments of foldersync.syncs: "" for every machine.
type SyncsArgs struct {
	Machine string `json:"machine"`
}

// IDArgs name a sync, for foldersync.remove.
type IDArgs struct {
	ID string `json:"id"`
}

// PauseArgs are the arguments of foldersync.pause.
type PauseArgs struct {
	ID     string `json:"id"`
	Paused bool   `json:"paused"`
}

// FolderArgs name a machine's sync, for foldersync.list.
type FolderArgs struct {
	Machine string `json:"machine"`
	Sync    string `json:"sync"`
}

// PathArgs name a path in it: foldersync.mkdir, foldersync.get.
type PathArgs struct {
	Machine string `json:"machine"`
	Sync    string `json:"sync"`
	Path    string `json:"path"`
}

// HashArgs are the arguments of foldersync.hash.
type HashArgs struct {
	Machine string   `json:"machine"`
	Sync    string   `json:"sync"`
	Paths   []string `json:"paths"`
}

// DeleteArgs are the arguments of foldersync.delete.
type DeleteArgs struct {
	Machine string `json:"machine"`
	Sync    string `json:"sync"`
	Path    string `json:"path"`
	Expect  Entry  `json:"expect"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// Handlers returns the plain actions by name.
func (s *Store) Handlers() map[string]rpc.Handler {
	return map[string]rpc.Handler{
		"foldersync.syncs": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[SyncsArgs](raw)
			if err != nil {
				return nil, err
			}
			return s.Syncs(a.Machine)
		},
		"foldersync.add": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[Sync](raw)
			if err != nil {
				return nil, err
			}
			return s.Add(Sync{Machine: a.Machine, Local: a.Local, Folder: a.Folder})
		},
		"foldersync.remove": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[IDArgs](raw)
			if err != nil {
				return nil, err
			}
			return struct{}{}, s.Remove(a.ID)
		},
		"foldersync.pause": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[PauseArgs](raw)
			if err != nil {
				return nil, err
			}
			return struct{}{}, s.SetPaused(a.ID, a.Paused)
		},
		"foldersync.allow": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[IDArgs](raw)
			if err != nil {
				return nil, err
			}
			return struct{}{}, s.SetAllow(a.ID)
		},
		"foldersync.list": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[FolderArgs](raw)
			if err != nil {
				return nil, err
			}
			return s.List(a.Machine, a.Sync)
		},
		"foldersync.hash": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[HashArgs](raw)
			if err != nil {
				return nil, err
			}
			return s.Hash(a.Machine, a.Sync, a.Paths)
		},
		"foldersync.mkdir": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[PathArgs](raw)
			if err != nil {
				return nil, err
			}
			return s.Mkdir(a.Machine, a.Sync, a.Path)
		},
		"foldersync.delete": func(ctx context.Context, raw json.RawMessage) (any, error) {
			a, err := decode[DeleteArgs](raw)
			if err != nil {
				return nil, err
			}
			return struct{}{}, s.Delete(a.Machine, a.Sync, a.Path, a.Expect)
		},
	}
}

// HandleGet is foldersync.get: a file of a synced folder, its entry first.
func (s *Store) HandleGet(ctx context.Context, raw json.RawMessage) (any, io.ReadCloser, error) {
	a, err := decode[PathArgs](raw)
	if err != nil {
		return nil, nil, err
	}
	e, body, err := s.Open(a.Machine, a.Sync, a.Path)
	if err != nil {
		return nil, nil, err
	}
	return e, body, nil
}

// HandlePut is foldersync.put: a file the agent sends.
func (s *Store) HandlePut(ctx context.Context, raw json.RawMessage, body io.Reader) (any, error) {
	a, err := decode[PutArgs](raw)
	if err != nil {
		return nil, err
	}
	return s.Put(ctx, a, body)
}

// Run watches the synced folders, and empties old trash now and then,
// until ctx ends.
func (s *Store) Run(ctx context.Context) {
	go s.runWatches(ctx)
	for {
		s.CleanTrash()
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Hour):
		}
	}
}

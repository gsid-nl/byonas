package disks

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Actions are the disk actions, for rpc.Server.Handle.
type Actions struct {
	Log    *slog.Logger
	Reader *Reader
	// Seen remembers the disks of pools; nil remembers nothing.
	Seen *Seen
	// list and test are replaceable for tests.
	list  func(context.Context) ([]Disk, error)
	test  func(ctx context.Context, path, kind string) error
	erase eraser
}

// NewActions returns the actions on this machine's disks.
func NewActions(log *slog.Logger) *Actions {
	r := NewReader()
	return &Actions{Log: log, Reader: r, Seen: NewSeen(SeenFile), list: r.List, test: StartTest, erase: newEraser()}
}

// HandleList is disks.list.
func (a *Actions) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := rpc.DecodeArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	list, err := a.list(ctx)
	if err == nil && a.Seen != nil {
		a.Seen.Note(list)
	}
	return list, err
}

// TestArgs are the arguments of disks.test.
type TestArgs struct {
	Disk string `json:"disk"` // sda, nvme0n1
	Test string `json:"test"` // short or long
}

// HandleTest starts a SMART self-test on a disk that is listed and says it
// can run one.
func (a *Actions) HandleTest(ctx context.Context, raw json.RawMessage) (any, error) {
	var args TestArgs
	if err := rpc.DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Test != "short" && args.Test != "long" {
		return nil, rpc.BadRequest("the test is short or long")
	}
	disks, err := a.list(ctx)
	if err != nil {
		return nil, err
	}
	for _, d := range disks {
		if d.Name != args.Disk {
			continue
		}
		if d.SMART == nil || !d.SMART.CanTest {
			return nil, rpc.BadRequest("%s does not run self-tests", d.Name)
		}
		if err := a.test(ctx, d.Path, args.Test); err != nil {
			return nil, err
		}
		a.Reader.Forget(d.Path)
		a.Log.Info("self-test started", "disk", d.Path, "test", args.Test)
		return struct{}{}, nil
	}
	return nil, rpc.BadRequest("no disk named %s", args.Disk)
}

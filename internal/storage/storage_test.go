package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// fakeZFS has pool tank with tank/media and a volume tank/vol, and the
// snapshot tank/media@one. It records every change asked of it.
type fakeZFS struct {
	mu    sync.Mutex // for what a goroutine of the actions adds to did
	did   []string
	pools []zfs.Pool // tank when nil
	// hang, when set, keeps Clear waiting until it is closed; Clear
	// returns clearErr.
	hang     chan struct{}
	clearErr error
	// removeErr is what Remove returns, offlineErr what Offline does.
	removeErr  error
	offlineErr error
}

func (f *fakeZFS) ListPools(context.Context) ([]zfs.Pool, error) {
	if f.pools != nil {
		return f.pools, nil
	}
	return []zfs.Pool{{Name: "tank"}}, nil
}
func (f *fakeZFS) CreatePool(_ context.Context, name string, props, fsProps map[string]string, vdevs []string) error {
	f.did = append(f.did, fmt.Sprintf("create pool %s %v %v %v", name, props, fsProps, vdevs))
	return nil
}
func (f *fakeZFS) AddVdevs(_ context.Context, pool string, vdevs []string) error {
	f.did = append(f.did, fmt.Sprintf("add %s %v", pool, vdevs))
	return nil
}
func (f *fakeZFS) Attach(_ context.Context, pool, target, device string) error {
	f.did = append(f.did, fmt.Sprintf("attach %s %s %s", pool, target, device))
	return nil
}
func (f *fakeZFS) Replace(_ context.Context, pool, old, device string) error {
	f.did = append(f.did, fmt.Sprintf("replace %s %s %s", pool, old, device))
	return nil
}
func (f *fakeZFS) Remove(_ context.Context, pool, device string) error {
	f.did = append(f.did, fmt.Sprintf("remove %s %s", pool, device))
	return f.removeErr
}
func (f *fakeZFS) StopRemove(_ context.Context, pool string) error {
	f.did = append(f.did, "stop remove "+pool)
	return nil
}
func (f *fakeZFS) Detach(_ context.Context, pool, device string) error {
	f.did = append(f.did, fmt.Sprintf("detach %s %s", pool, device))
	return nil
}
func (f *fakeZFS) LabelClear(_ context.Context, device string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, "labelclear "+device)
	return nil
}
func (f *fakeZFS) WaitRemove(_ context.Context, pool string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.did = append(f.did, "wait remove "+pool)
	return nil
}
func (f *fakeZFS) Expand(_ context.Context, pool string, devices []string) error {
	f.did = append(f.did, fmt.Sprintf("expand %s %v", pool, devices))
	return nil
}
func (f *fakeZFS) SetPoolProp(_ context.Context, pool, prop, value string) error {
	f.did = append(f.did, fmt.Sprintf("set %s %s=%s", pool, prop, value))
	return nil
}
func (f *fakeZFS) Offline(_ context.Context, pool, device string) error {
	f.did = append(f.did, fmt.Sprintf("offline %s %s", pool, device))
	return f.offlineErr
}
func (f *fakeZFS) Online(_ context.Context, pool, device string) error {
	f.did = append(f.did, fmt.Sprintf("online %s %s", pool, device))
	return nil
}
func (f *fakeZFS) Clear(_ context.Context, pool string) error {
	if f.hang != nil {
		<-f.hang
	}
	return f.clearErr
}
func (f *fakeZFS) ListDatasets(context.Context) ([]zfs.Dataset, error) {
	return []zfs.Dataset{{Name: "tank", Type: "filesystem"}, {Name: "tank/media", Type: "filesystem"}, {Name: "tank/vol", Type: "volume"}}, nil
}
func (f *fakeZFS) ListSnapshots(context.Context, ...string) ([]zfs.Snapshot, error) {
	return []zfs.Snapshot{{Name: "tank/media@one", Dataset: "tank/media", Snapshot: "one"}}, nil
}
func (f *fakeZFS) Scrub(_ context.Context, pool string, stop bool) error {
	f.did = append(f.did, fmt.Sprintf("scrub %s stop=%v", pool, stop))
	return nil
}
func (f *fakeZFS) CreateDataset(_ context.Context, name string, props map[string]string) error {
	f.did = append(f.did, fmt.Sprintf("create %s %v", name, props))
	return nil
}
func (f *fakeZFS) SetProps(_ context.Context, name string, props map[string]string) error {
	f.did = append(f.did, fmt.Sprintf("set %s %v", name, props))
	return nil
}
func (f *fakeZFS) Destroy(_ context.Context, name string, recursive bool) error {
	f.did = append(f.did, fmt.Sprintf("destroy %s r=%v", name, recursive))
	return nil
}
func (f *fakeZFS) TakeSnapshot(_ context.Context, dataset, name string, recursive bool) error {
	f.did = append(f.did, fmt.Sprintf("snapshot %s@%s r=%v", dataset, name, recursive))
	return nil
}

func actions() (*Actions, *fakeZFS) {
	f := &fakeZFS{}
	return &Actions{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), ZFS: f}, f
}

func badRequest(err error) bool {
	var e *rpc.Error
	return errors.As(err, &e) && e.Code == rpc.CodeBadRequest
}

type handler func(context.Context, json.RawMessage) (any, error)

func TestActions(t *testing.T) {
	cases := []struct {
		name string
		act  string
		args string
		did  string // "" when the action must be refused
	}{
		{"scrub", "scrub", `{"pool":"tank"}`, "scrub tank stop=false"},
		{"stop scrub", "scrub", `{"pool":"tank","stop":true}`, "scrub tank stop=true"},
		{"scrub unknown pool", "scrub", `{"pool":"other"}`, ""},
		{"scrub a dataset", "scrub", `{"pool":"tank/media"}`, ""},

		{"create", "create", `{"name":"tank/media/films","compression":"zstd","quota":"1073741824"}`, "create tank/media/films map[compression:zstd quota:1073741824]"},
		{"create, inherit and no quota", "create", `{"name":"tank/photos","compression":"","quota":"none"}`, "create tank/photos map[]"},
		{"create existing", "create", `{"name":"tank/media"}`, ""},
		{"create without parent", "create", `{"name":"tank/nope/films"}`, ""},
		{"create in a volume", "create", `{"name":"tank/vol/x"}`, ""},
		{"create a pool", "create", `{"name":"newpool"}`, ""},
		{"create bad compression", "create", `{"name":"tank/x","compression":"lz4; rm -rf /"}`, ""},
		{"create bad quota", "create", `{"name":"tank/x","quota":"10G"}`, ""},
		{"create unknown property", "create", `{"name":"tank/x","mountpoint":"/etc"}`, ""},

		{"set", "set", `{"name":"tank/media","atime":"off","compression":""}`, "set tank/media map[atime:off compression:]"},
		{"set unknown dataset", "set", `{"name":"tank/other","atime":"off"}`, ""},
		{"set bad atime", "set", `{"name":"tank/media","atime":"maybe"}`, ""},
		{"set schedule", "set", `{"name":"tank/media","snapshots":"daily=14, hourly=24"}`, "set tank/media map[byonas:snapshots:hourly=24,daily=14]"},
		{"set schedule off", "set", `{"name":"tank/media","snapshots":"off"}`, "set tank/media map[byonas:snapshots:off]"},
		{"inherit schedule", "set", `{"name":"tank/media","snapshots":""}`, "set tank/media map[byonas:snapshots:]"},
		{"set bad schedule", "set", `{"name":"tank/media","snapshots":"hourly=24; rm -rf /"}`, ""},
		{"create with schedule", "create", `{"name":"tank/x","snapshots":"weekly=4"}`, "create tank/x map[byonas:snapshots:weekly=4]"},

		{"destroy", "destroy", `{"name":"tank/media","recursive":true}`, "destroy tank/media r=true"},
		{"destroy pool root", "destroy", `{"name":"tank"}`, ""},
		{"destroy unknown", "destroy", `{"name":"tank/gone"}`, ""},

		{"snapshot", "snapshot", `{"dataset":"tank/media","name":"manual-1"}`, "snapshot tank/media@manual-1 r=false"},
		{"snapshot unknown dataset", "snapshot", `{"dataset":"tank/gone","name":"x"}`, ""},
		{"snapshot bad name", "snapshot", `{"dataset":"tank/media","name":"a@b"}`, ""},

		{"destroy snapshot", "destroysnap", `{"name":"tank/media@one"}`, "destroy tank/media@one r=false"},
		{"destroy unknown snapshot", "destroysnap", `{"name":"tank/media@two"}`, ""},
		{"destroy snapshot without @", "destroysnap", `{"name":"tank/media"}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, f := actions()
			h := map[string]handler{
				"scrub": a.HandleScrub, "create": a.HandleCreate, "set": a.HandleSet, "destroy": a.HandleDestroy,
				"snapshot": a.HandleSnapshot, "destroysnap": a.HandleDestroySnapshot,
			}[c.act]
			_, err := h(context.Background(), json.RawMessage(c.args))
			switch {
			case c.did == "" && !badRequest(err):
				t.Fatalf("got %v, want bad_request", err)
			case c.did == "" && len(f.did) > 0:
				t.Fatalf("refused, but did %v", f.did)
			case c.did != "" && (err != nil || len(f.did) != 1 || f.did[0] != c.did):
				t.Fatalf("got %v, did %v; want %q", err, f.did, c.did)
			}
		})
	}
}

// TestSuspended: zpool waits without end for a pool that lost its disks, so
// nothing is asked of it.
func TestSuspended(t *testing.T) {
	a, f := actions()
	f.pools = []zfs.Pool{{Name: "tank", Health: zfs.Suspended}}
	for name, err := range map[string]error{
		"scrub": func() error {
			_, err := a.HandleScrub(context.Background(), json.RawMessage(`{"pool":"tank"}`))
			return err
		}(),
		"grow": func() error {
			_, err := a.HandleGrowPool(context.Background(), json.RawMessage(`{"pool":"tank","how":"disk","disks":["sdb"]}`))
			return err
		}(),
	} {
		if !badRequest(err) || !strings.Contains(err.Error(), "resume the pool") || len(f.did) > 0 {
			t.Errorf("%s: %v, did %v", name, err, f.did)
		}
	}
}

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// repairActions has tank, a mirror of ata-A (guid 11) and a disk that is
// gone (guid 22), with nvme-C (guid 33) as cache and ata-S (guid 66) as
// spare; busy, where disk 44 is being replaced by 45; standin, where spare
// 78 stands in for disk 77; and gone, SUSPENDED. Free are sdc (2000 bytes)
// and sdd (500 bytes); a replacement must hold 1000.
func repairActions() (*Actions, *fakeZFS) {
	a, f := actions()
	leaf := func(guid, name, state string) zfs.Vdev {
		return zfs.Vdev{Name: name, GUID: guid, Type: "disk", State: state, ReplaceSize: 1000}
	}
	f.pools = []zfs.Pool{
		{Name: "tank", Health: "DEGRADED", Status: zfs.Status{Vdevs: []zfs.Vdev{
			{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{leaf("11", "ata-A-part1", "ONLINE"), leaf("22", "22", "UNAVAIL")}},
			{Name: "cache", Type: "cache", Children: []zfs.Vdev{leaf("33", "nvme-C", "ONLINE")}},
			{Name: "spares", Type: "spares", Children: []zfs.Vdev{leaf("66", "ata-S", "AVAIL")}},
		}}},
		{Name: "standin", Health: "DEGRADED", Status: zfs.Status{Vdevs: []zfs.Vdev{
			{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{
				leaf("76", "ata-G", "ONLINE"),
				{Name: "spare-1", Type: "spare", Children: []zfs.Vdev{leaf("77", "77", "UNAVAIL"), leaf("78", "ata-T", "INUSE")}},
			}},
			{Name: "spares", Type: "spares", Children: []zfs.Vdev{leaf("78", "ata-T", "INUSE")}},
		}}},
		{Name: "busy", Health: "DEGRADED", Status: zfs.Status{Vdevs: []zfs.Vdev{
			{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{
				leaf("43", "ata-E", "ONLINE"),
				{Name: "replacing-1", Type: "replacing", Children: []zfs.Vdev{leaf("44", "44", "UNAVAIL"), leaf("45", "ata-F", "ONLINE")}},
			}},
		}}},
		{Name: "gone", Health: zfs.Suspended, Status: zfs.Status{Vdevs: []zfs.Vdev{leaf("55", "55", "UNAVAIL")}}},
	}
	disk := func(name, id string, size uint64, uses ...disks.Use) disks.Disk {
		return disks.Disk{Name: name, Path: "/dev/" + name, ID: id, Size: size, UsedBy: append([]disks.Use{}, uses...)}
	}
	a.Disks = func(context.Context) ([]disks.Disk, error) {
		return []disks.Disk{
			disk("sda", "ata-A", 2000, disks.Use{Kind: "pool", Name: "tank", Device: "sda1"}),
			disk("sdc", "ata-C", 2000), disk("sdd", "ata-D", 500),
		}, nil
	}
	return a, f
}

func TestReplace(t *testing.T) {
	cases := []struct {
		name string
		args string
		did  string // "" when the action must be refused
	}{
		{"a disk that is gone", `{"pool":"tank","old":"22","disk":"sdc","confirm":"sdc"}`, "replace tank 22 /dev/disk/by-id/ata-C"},
		{"a disk that still works", `{"pool":"tank","old":"11","disk":"sdc","confirm":"sdc"}`, "replace tank 11 /dev/disk/by-id/ata-C"},
		{"not confirmed", `{"pool":"tank","old":"22","disk":"sdc","confirm":"sdd"}`, ""},
		{"too small", `{"pool":"tank","old":"22","disk":"sdd","confirm":"sdd"}`, ""},
		{"a disk in use", `{"pool":"tank","old":"22","disk":"sda","confirm":"sda"}`, ""},
		{"the cache", `{"pool":"tank","old":"33","disk":"sdd","confirm":"sdd"}`, "add tank [cache /dev/disk/by-id/ata-D]; remove tank 33"},
		{"the spare", `{"pool":"tank","old":"66","disk":"sdc","confirm":"sdc"}`, "add tank [spare /dev/disk/by-id/ata-C]; remove tank 66"},
		{"a spare too small for the pool", `{"pool":"tank","old":"66","disk":"sdd","confirm":"sdd"}`, ""},
		{"the failed disk a spare stands in for", `{"pool":"standin","old":"77","disk":"sdc","confirm":"sdc"}`, "replace standin 77 /dev/disk/by-id/ata-C"},
		{"the spare standing in", `{"pool":"standin","old":"78","disk":"sdc","confirm":"sdc"}`, ""},
		{"no such disk in the pool", `{"pool":"tank","old":"43","disk":"sdc","confirm":"sdc"}`, ""},
		{"no old disk", `{"pool":"tank","disk":"sdc","confirm":"sdc"}`, ""},
		{"being replaced already", `{"pool":"busy","old":"44","disk":"sdc","confirm":"sdc"}`, ""},
		{"the other disk of a mirror being repaired", `{"pool":"busy","old":"43","disk":"sdc","confirm":"sdc"}`, "replace busy 43 /dev/disk/by-id/ata-C"},
		{"suspended pool", `{"pool":"gone","old":"55","disk":"sdc","confirm":"sdc"}`, ""},
		{"unknown pool", `{"pool":"other","old":"22","disk":"sdc","confirm":"sdc"}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, f := repairActions()
			_, err := a.HandleReplace(context.Background(), json.RawMessage(c.args))
			if c.did == "" {
				if !badRequest(err) || len(f.did) != 0 {
					t.Fatalf("not refused: err %v, did %v", err, f.did)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(f.did, "; "); got != c.did {
				t.Errorf("did %s, want %s", got, c.did)
			}
		})
	}
}

// When the old cache or spare cannot be removed, the new one is in: the
// answer says so, and how to remove the old one by hand.
func TestReplaceRemoveFails(t *testing.T) {
	a, f := repairActions()
	f.removeErr = &rpc.Error{Code: rpc.CodeFailed, Message: "cannot remove 33: no such device"}
	_, err := a.HandleReplace(context.Background(), json.RawMessage(`{"pool":"tank","old":"33","disk":"sdc","confirm":"sdc"}`))
	if err == nil || !strings.Contains(err.Error(), "sdc is added as cache") || !strings.Contains(err.Error(), "zpool remove tank 33") {
		t.Fatalf("err %v", err)
	}
}

func TestClear(t *testing.T) {
	a, _ := repairActions()
	if _, err := a.HandleClear(context.Background(), json.RawMessage(`{"pool":"gone"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.HandleClear(context.Background(), json.RawMessage(`{"pool":"other"}`)); !badRequest(err) {
		t.Fatalf("unknown pool: %v", err)
	}
}

// zpool clear of a SUSPENDED pool whose disk is still gone fails at once
// with "I/O error": the answer says what to do.
func TestClearDiskStillGone(t *testing.T) {
	a, f := repairActions()
	f.clearErr = &rpc.Error{Code: rpc.CodeFailed, Message: "cannot clear errors for gone: I/O error"}
	_, err := a.HandleClear(context.Background(), json.RawMessage(`{"pool":"gone"}`))
	var e *rpc.Error
	if !errors.As(err, &e) || e.Code != rpc.CodeFailed || !strings.Contains(e.Message, "Connect all of them") || !strings.Contains(e.Message, "I/O error") {
		t.Fatalf("got %v", err)
	}
}

// A zpool clear that hangs: the answer comes after clearWait, and a second
// try waits until the first is over.
func TestClearHangs(t *testing.T) {
	a, f := repairActions()
	a.clearWait = 10 * time.Millisecond
	f.hang = make(chan struct{})
	clear := func() error {
		_, err := a.HandleClear(context.Background(), json.RawMessage(`{"pool":"gone"}`))
		return err
	}
	var e *rpc.Error
	if err := clear(); !errors.As(err, &e) || e.Code != rpc.CodeFailed {
		t.Fatalf("first try: %v, want failed", err)
	}
	if err := clear(); !badRequest(err) {
		t.Fatalf("second try while the first hangs: %v, want refused", err)
	}
	close(f.hang)
	for deadline := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
		a.mu.Lock()
		busy := a.clearing["gone"]
		a.mu.Unlock()
		if !busy {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the first try never ended")
		}
	}
	if err := clear(); err != nil {
		t.Fatalf("after the first try ended: %v", err)
	}
}

func TestOffline(t *testing.T) {
	cases := []struct {
		name string
		args string
		did  string // "" when the action must be refused
	}{
		{"a disk of a mirror", `{"pool":"tank","disk":"11"}`, "offline tank 11"},
		{"the cache", `{"pool":"tank","disk":"33"}`, "remove tank 33"},
		{"the spare", `{"pool":"tank","disk":"66"}`, "remove tank 66"},
		{"the spare standing in", `{"pool":"standin","disk":"78"}`, ""},
		{"being replaced already", `{"pool":"busy","disk":"44"}`, ""},
		{"suspended pool", `{"pool":"gone","disk":"55"}`, ""},
		{"no such disk", `{"pool":"tank","disk":"99"}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, f := repairActions()
			a.Seen = disks.NewSeen(t.TempDir() + "/seen.json")
			_, err := a.HandleOffline(context.Background(), json.RawMessage(c.args))
			if c.did == "" {
				if !badRequest(err) || len(f.did) != 0 {
					t.Fatalf("not refused: err %v, did %v", err, f.did)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(f.did, "; "); got != c.did {
				t.Errorf("did %s, want %s", got, c.did)
			}
		})
	}
}

// A cache taken out is remembered, and the next replace adds the new disk
// in its place; online instead forgets it.
func TestOfflineCacheThenReplace(t *testing.T) {
	a, f := repairActions()
	a.Seen = disks.NewSeen(t.TempDir() + "/seen.json")
	if _, err := a.HandleOffline(context.Background(), json.RawMessage(`{"pool":"tank","disk":"33"}`)); err != nil {
		t.Fatal(err)
	}
	f.pools[0].Vdevs = f.pools[0].Vdevs[:1] // zpool remove took the cache out
	if k, _ := a.Seen.Get("33"); !k.Out || k.Pool != "tank" || k.Role != "cache" {
		t.Fatalf("seen %+v", k)
	}
	f.did = nil
	if _, err := a.HandleReplace(context.Background(), json.RawMessage(`{"pool":"tank","old":"33","disk":"sdd","confirm":"sdd"}`)); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.did, "; "); got != "add tank [cache /dev/disk/by-id/ata-D]" {
		t.Errorf("did %s", got)
	}
	if _, ok := a.Seen.Get("33"); ok {
		t.Error("still remembered after the new cache was added")
	}

	a.Seen.Set("66", disks.Known{Pool: "tank", Role: "spares", Out: true})
	if _, err := a.HandleOnline(context.Background(), json.RawMessage(`{"pool":"tank","disk":"66"}`)); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Seen.Get("66"); ok {
		t.Error("online did not forget the spare taken out")
	}
}

// zpool refuses to take out the last copy; the answer says what to do.
func TestOfflineNoReplicas(t *testing.T) {
	a, f := repairActions()
	f.offlineErr = &rpc.Error{Code: rpc.CodeFailed, Message: "cannot offline 11: no valid replicas"}
	_, err := a.HandleOffline(context.Background(), json.RawMessage(`{"pool":"tank","disk":"11"}`))
	if !badRequest(err) || !strings.Contains(err.Error(), "put the new disk in next to it") {
		t.Fatalf("got %v", err)
	}
}

func TestOnline(t *testing.T) {
	a, f := repairActions()
	f.pools[0].Vdevs[0].Children[0].State = "OFFLINE"
	if _, err := a.HandleOnline(context.Background(), json.RawMessage(`{"pool":"tank","disk":"11"}`)); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.did, "; "); got != "online tank 11" {
		t.Errorf("did %s", got)
	}
	f.did = nil
	if _, err := a.HandleOnline(context.Background(), json.RawMessage(`{"pool":"tank","disk":"33"}`)); !badRequest(err) || len(f.did) != 0 {
		t.Fatalf("a disk in use: err %v, did %v", err, f.did)
	}
}

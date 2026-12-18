package storage

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

func leaf(name, guid, state string) zfs.Vdev {
	return zfs.Vdev{Name: name, Type: "disk", GUID: guid, State: state}
}

func group2(name, typ, guid string, children ...zfs.Vdev) zfs.Vdev {
	return zfs.Vdev{Name: name, Type: typ, GUID: guid, State: "ONLINE", Children: children}
}

// removePools: tank has two data mirrors (one with a failed disk), a log
// mirror, a cache disk and two spares, one standing in; raid is one RAID-Z
// group; one is a single mirror; busy is moving data off a mirror already.
func removePools() []zfs.Pool {
	tank := zfs.Pool{Name: "tank", Health: "DEGRADED"}
	tank.Vdevs = []zfs.Vdev{
		group2("mirror-0", "mirror", "m0", leaf("sda", "g1", "ONLINE"), leaf("sdb", "g2", "ONLINE")),
		group2("mirror-1", "mirror", "m1", leaf("sdc", "g3", "ONLINE"), leaf("sdd", "g4", "FAULTED")),
		group2("logs", "logs", "", group2("mirror-2", "mirror", "m2", leaf("nvme0n1", "g5", "ONLINE"), leaf("nvme1n1", "g6", "ONLINE"))),
		group2("cache", "cache", "", leaf("nvme2n1", "g7", "ONLINE")),
		group2("spares", "spares", "", leaf("sde", "g8", "AVAIL"), leaf("sdf", "g9", "INUSE")),
	}
	tank.Vdevs[0].Alloc = 3 << 30
	raid := zfs.Pool{Name: "raid", Health: "ONLINE"}
	raid.Vdevs = []zfs.Vdev{group2("raidz1-0", "raidz", "r0", leaf("sdg", "r1", "ONLINE"), leaf("sdh", "r2", "ONLINE"), leaf("sdi", "r3", "ONLINE"))}
	one := zfs.Pool{Name: "one", Health: "ONLINE"}
	one.Vdevs = []zfs.Vdev{group2("mirror-0", "mirror", "o0", leaf("sdj", "o1", "ONLINE"), leaf("sdk", "o2", "ONLINE"))}
	busy := zfs.Pool{Name: "busy", Health: "ONLINE"}
	busy.Vdevs = []zfs.Vdev{
		group2("mirror-0", "mirror", "b0", leaf("sdl", "b1", "ONLINE"), leaf("sdm", "b2", "ONLINE")),
		group2("mirror-1", "mirror", "b3", leaf("sdn", "b4", "ONLINE"), leaf("sdo", "b5", "ONLINE")),
	}
	busy.Vdevs[1].Removing = true
	busy.Removal = &zfs.Removal{State: "SCANNING"}
	return []zfs.Pool{tank, raid, one, busy}
}

func TestRemove(t *testing.T) {
	for _, c := range []struct {
		pool, guid string
		did        string // "" when refused
		refusal    string
	}{
		{"tank", "g1", "detach tank g1", ""},
		{"tank", "g4", "detach tank g4", ""}, // the failed disk of a mirror
		{"tank", "g3", "", "no other disk of mirror-1 is ONLINE"},
		{"tank", "m0", "remove tank m0", ""},
		{"tank", "m2", "remove tank m2", ""}, // the log mirror
		{"tank", "g5", "detach tank g5", ""}, // a disk of it
		{"tank", "g7", "remove tank g7", ""},
		{"tank", "g8", "remove tank g8", ""},
		{"tank", "g9", "", "stands in for a failed disk"},
		{"tank", "nope", "", "has no disk or group"},
		{"tank", "", "", "has no disk or group"},
		{"raid", "r0", "", "cannot take a RAID-Z group"},
		{"raid", "r1", "", "cannot leave a RAID-Z group"},
		{"one", "o0", "", "is all the data of one"},
		{"one", "o1", "detach one o1", ""},
		{"busy", "b1", "", "still moving the data"},
	} {
		a, f := actions()
		f.pools = removePools()
		raw, _ := json.Marshal(RemoveArgs{Pool: c.pool, GUID: c.guid})
		_, err := a.HandleRemove(context.Background(), raw)
		switch {
		case c.did != "" && (err != nil || !slices.Equal(f.did, []string{c.did})):
			t.Errorf("%s %s: did %q, err %v", c.pool, c.guid, f.did, err)
		case c.did == "" && (err == nil || !strings.Contains(err.Error(), c.refusal) || len(f.did) != 0):
			t.Errorf("%s %s: did %q, err %v, want %q", c.pool, c.guid, f.did, err, c.refusal)
		}
	}
}

// TestRemoveClearsLabels: a disk that left keeps a label naming the pool,
// which byonasd clears: at once after a detach, after the data moved for a
// group that is evacuated.
func TestRemoveClearsLabels(t *testing.T) {
	for _, c := range []struct {
		guid string
		did  []string
	}{
		{"g1", []string{"detach tank g1", "labelclear /dev/sda1"}},
		{"m0", []string{"remove tank m0", "wait remove tank", "labelclear /dev/sda1", "labelclear /dev/sdb1"}},
	} {
		a, f := actions()
		f.pools = removePools()
		f.pools[0].Vdevs[0].Children[0].Path = "/dev/sda1"
		f.pools[0].Vdevs[0].Children[1].Path = "/dev/sdb1"
		raw, _ := json.Marshal(RemoveArgs{Pool: "tank", GUID: c.guid})
		if _, err := a.HandleRemove(context.Background(), raw); err != nil {
			t.Fatal(err)
		}
		a.labels.Wait()
		if !slices.Equal(f.did, c.did) {
			t.Errorf("%s: did %q, want %q", c.guid, f.did, c.did)
		}
	}
}

func TestRemoveOutOfSpace(t *testing.T) {
	a, f := actions()
	f.pools = removePools()
	f.removeErr = &rpc.Error{Code: rpc.CodeFailed, Message: "cannot remove mirror-0: out of space"}
	raw, _ := json.Marshal(RemoveArgs{Pool: "tank", GUID: "m0"})
	_, err := a.HandleRemove(context.Background(), raw)
	if err == nil || !strings.Contains(err.Error(), "too little free space for the 3.0 GiB on mirror-0") {
		t.Errorf("err %v", err)
	}
}

func TestRemoveStop(t *testing.T) {
	a, f := actions()
	f.pools = removePools()
	raw, _ := json.Marshal(RemoveArgs{Pool: "busy", Stop: true})
	if _, err := a.HandleRemove(context.Background(), raw); err != nil || !slices.Equal(f.did, []string{"stop remove busy"}) {
		t.Errorf("did %q, err %v", f.did, err)
	}
	raw, _ = json.Marshal(RemoveArgs{Pool: "one", Stop: true})
	if _, err := a.HandleRemove(context.Background(), raw); err == nil {
		t.Error("stopped a removal that is not running")
	}
}

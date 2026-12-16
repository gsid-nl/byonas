package disks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
)

func TestMapperAndLeftovers(t *testing.T) {
	// sdb1 holds an LVM volume nothing mounts; sdc1 the rest of a pool that
	// is not imported, sdc9 a file system nobody mounts; sdd only an empty
	// partition table entry.
	out := `{"blockdevices":[
	 {"name":"sdb","path":"/dev/sdb","type":"disk","size":1,"rota":true,"ro":false,"children":[
	  {"name":"sdb1","path":"/dev/sdb1","type":"part","size":1,"fstype":"LVM2_member","children":[
	   {"name":"vg0-data","path":"/dev/mapper/vg0-data","type":"lvm","size":1,"fstype":"ext4","mountpoints":[null]}]}]},
	 {"name":"sdc","path":"/dev/sdc","type":"disk","size":1,"rota":true,"ro":false,"children":[
	  {"name":"sdc1","path":"/dev/sdc1","type":"part","size":1,"fstype":"zfs_member","label":"old"},
	  {"name":"sdc9","path":"/dev/sdc9","type":"part","size":1,"fstype":"ext4","mountpoints":[null]}]},
	 {"name":"sdd","path":"/dev/sdd","type":"disk","size":1,"rota":true,"ro":false,"children":[
	  {"name":"sdd1","path":"/dev/sdd1","type":"part","size":1}]},
	 {"name":"sde","path":"/dev/sde","type":"disk","size":1,"rota":true,"ro":false}]}`
	disks, err := parseLsblk([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range disks {
		var uses []string
		for _, u := range d.UsedBy {
			uses = append(uses, u.Kind+":"+u.Name)
		}
		got = append(got, d.Name+" "+strings.Join(uses, ",")+" "+map[bool]string{true: "erasable", false: "-"}[d.leftovers()])
	}
	want := []string{"sdb mapper:vg0-data -", "sdc pool:old,filesystem:ext4 erasable", "sdd  erasable", "sde  -"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

type eraseFake struct {
	before, after []Disk
	asked         int
	calls         []string
}

func (f *eraseFake) uses(context.Context) ([]Disk, error) {
	f.asked++
	if f.asked == 1 {
		return f.before, nil
	}
	return f.after, nil
}

func (f *eraseFake) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	return nil, nil
}

func eraseSetup(t *testing.T, before []Disk) (eraser, *eraseFake) {
	dir := t.TempDir()
	for _, p := range []string{"sdc/sdc1/partition", "sdc/sdc9/partition", "sdc/queue/rotational"} {
		os.MkdirAll(filepath.Join(dir, "block", filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(dir, "block", p), nil, 0o644)
	}
	os.WriteFile(filepath.Join(dir, "fstab"), []byte("# /etc/fstab\nUUID=root-uuid / ext4 defaults 0 1\n"), 0o644)
	f := &eraseFake{before: before, after: []Disk{{Name: "sdc", Path: "/dev/sdc", UsedBy: []Use{}}}}
	e := eraser{uses: f.uses, run: f.run, sysBlock: filepath.Join(dir, "block"), tabs: []string{filepath.Join(dir, "fstab")},
		ids: func(_ context.Context, path string) ([]string, error) {
			if path == "/dev/sdr" {
				return []string{"/dev/sdr", "/dev/sdr1", "UUID=root-uuid"}, nil
			}
			return []string{path, path + "1", "UUID=other"}, nil
		}}
	return e, f
}

func TestErase(t *testing.T) {
	leftover := Disk{Name: "sdc", Path: "/dev/sdc", Partitions: 2, Erasable: true,
		UsedBy: []Use{{Kind: "pool", Name: "old", Device: "sdc1"}, {Kind: "filesystem", Name: "ext4", Device: "sdc9"}}}
	e, f := eraseSetup(t, []Disk{leftover})
	if err := e.Erase(context.Background(), "sdc"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"zpool labelclear -f /dev/sdc1",
		"wipefs --all /dev/sdc1",
		"wipefs --all /dev/sdc9",
		"wipefs --all /dev/sdc",
		"udevadm settle --timeout=10",
	}
	if !slices.Equal(f.calls, want) {
		t.Errorf("ran %q", f.calls)
	}
}

// TestEraseGone: a disk that is not there any more at the end was not seen
// empty, so that is not a success.
func TestEraseGone(t *testing.T) {
	e, f := eraseSetup(t, []Disk{{Name: "sdc", Path: "/dev/sdc", Partitions: 1, Erasable: true, UsedBy: []Use{}}})
	f.after = []Disk{{Name: "sda", Path: "/dev/sda"}}
	if err := e.Erase(context.Background(), "sdc"); err == nil || !strings.Contains(err.Error(), "disappeared") {
		t.Errorf("%v", err)
	}
}

func TestEraseRefused(t *testing.T) {
	for _, d := range []Disk{
		{Name: "sdc", Path: "/dev/sdc", Partitions: 1, UsedBy: []Use{{Kind: "pool", Name: "tank", Imported: true, Device: "sdc1"}}},
		{Name: "sdc", Path: "/dev/sdc", Partitions: 1, UsedBy: []Use{{Kind: "mount", Name: "/srv", Device: "sdc1"}}},
		{Name: "sdc", Path: "/dev/sdc", Partitions: 1, UsedBy: []Use{{Kind: "mapper", Name: "vg0-data", Device: "sdc1"}}},
		{Name: "sdc", Path: "/dev/sdc", UsedBy: []Use{}},                                                                                  // empty already
		{Name: "sdr", Path: "/dev/sdr", Partitions: 1, Erasable: true, UsedBy: []Use{{Kind: "filesystem", Name: "ext4", Device: "sdr1"}}}, // in fstab
	} {
		e, f := eraseSetup(t, []Disk{d})
		var rpcErr *rpc.Error
		if err := e.Erase(context.Background(), d.Name); !errors.As(err, &rpcErr) || rpcErr.Code != rpc.CodeBadRequest {
			t.Errorf("%+v: %v, want a bad request", d.UsedBy, err)
		}
		if len(f.calls) > 0 {
			t.Errorf("%+v: ran %q", d.UsedBy, f.calls)
		}
	}
}

func TestHandleEraseConfirm(t *testing.T) {
	a := &Actions{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Reader: NewReader()}
	raw, _ := json.Marshal(EraseArgs{Disk: "sdc", Confirm: "sdb"})
	if _, err := a.HandleErase(context.Background(), raw); err == nil || !strings.Contains(err.Error(), "type the disk's name") {
		t.Errorf("unconfirmed: %v", err)
	}
}

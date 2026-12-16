package disks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// EraseArgs are the arguments of disks.erase.
type EraseArgs struct {
	Disk    string `json:"disk"`    // sdb, nvme1n1
	Confirm string `json:"confirm"` // the disk's name again, typed by hand
}

// eraser holds what Erase reads and runs; replaceable for tests.
type eraser struct {
	uses     func(context.Context) ([]Disk, error)
	run      func(ctx context.Context, name string, args ...string) ([]byte, error)
	sysBlock string   // /sys/block
	tabs     []string // /etc/fstab, /etc/crypttab
	ids      func(ctx context.Context, path string) ([]string, error)
}

func newEraser() eraser {
	return eraser{uses: Uses, run: runCombined, sysBlock: "/sys/block", tabs: []string{"/etc/fstab", "/etc/crypttab"}, ids: deviceIDs}
}

func runCombined(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// deviceIDs returns every name a disk and its partitions go by in fstab
// or crypttab: /dev/sdb1, UUID=..., PARTUUID=..., LABEL=..., PARTLABEL=...
func deviceIDs(ctx context.Context, path string) ([]string, error) {
	out, err := runCombined(ctx, "lsblk", "--json", "--list", "-o", "PATH,UUID,PARTUUID,LABEL,PARTLABEL", path)
	if err != nil {
		return nil, fmt.Errorf("lsblk %s: %v: %s", path, err, strings.TrimSpace(string(out)))
	}
	var doc struct {
		Blockdevices []map[string]*string `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, err
	}
	var ids []string
	for _, b := range doc.Blockdevices {
		for _, k := range []string{"path", "uuid", "partuuid", "label", "partlabel"} {
			if v := b[k]; v != nil && *v != "" {
				if k == "path" {
					ids = append(ids, *v)
				} else {
					ids = append(ids, strings.ToUpper(k)+"="+*v)
				}
			}
		}
	}
	return ids, nil
}

// inTabs returns the line of fstab or crypttab that names one of ids.
func (e eraser) inTabs(ids []string) string {
	for _, tab := range e.tabs {
		b, err := os.ReadFile(tab)
		if err != nil {
			continue
		}
		for l := range strings.SplitSeq(string(b), "\n") {
			f := strings.Fields(l)
			if len(f) == 0 || strings.HasPrefix(f[0], "#") {
				continue
			}
			src := f[0]
			if strings.HasSuffix(tab, "crypttab") && len(f) > 1 {
				src = f[1]
			}
			src = strings.Trim(src, `"`)
			if strings.HasPrefix(src, "/dev/disk/") {
				if p, err := filepath.EvalSymlinks(src); err == nil {
					src = p
				}
			}
			if slices.Contains(ids, src) {
				return tab + ": " + strings.TrimSpace(l)
			}
		}
	}
	return ""
}

// partitions returns the partitions the kernel knows on a disk.
func (e eraser) partitions(disk string) []string {
	var parts []string
	entries, _ := os.ReadDir(filepath.Join(e.sysBlock, disk))
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), disk) && fileExists(filepath.Join(e.sysBlock, disk, en.Name(), "partition")) {
			parts = append(parts, en.Name())
		}
	}
	slices.Sort(parts)
	return parts
}

func fileExists(f string) bool {
	_, err := os.Stat(f)
	return err == nil
}

// Erase wipes what is left on a disk: the ZFS labels of a pool that is not
// imported, the signatures of file systems nobody mounts, and the partition
// table. It refuses a disk that is in use, or that fstab or crypttab name.
func (e eraser) Erase(ctx context.Context, name string) error {
	list, err := e.uses(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(d Disk) bool { return d.Name == name })
	if i < 0 {
		return rpc.BadRequest("no disk named %s", name)
	}
	d := list[i]
	switch {
	case !d.Erasable && d.Free() && d.Partitions == 0:
		return rpc.BadRequest("%s is empty already", name)
	case !d.Erasable:
		var uses []string
		for _, u := range d.UsedBy {
			if !(u.Kind == "pool" && !u.Imported || u.Kind == "filesystem") {
				uses = append(uses, u.Kind+" "+u.Name)
			}
		}
		return rpc.BadRequest("%s is in use (%s): byonas only erases what is left over", name, strings.Join(uses, ", "))
	}
	ids, err := e.ids(ctx, d.Path)
	if err != nil {
		return err
	}
	if line := e.inTabs(ids); line != "" {
		return rpc.BadRequest("%s is named in %s; take it out there first", name, line)
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	// ZFS keeps labels at both ends of a device; wipefs may miss the ones
	// at the end, zpool labelclear does not.
	for _, u := range d.UsedBy {
		if u.Kind == "pool" {
			e.run(ctx, "zpool", "labelclear", "-f", "/dev/"+u.Device)
		}
	}
	for _, p := range e.partitions(name) {
		if out, err := e.run(ctx, "wipefs", "--all", "/dev/"+p); err != nil {
			return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("wipefs /dev/%s: %s", p, strings.TrimSpace(string(out)))}
		}
	}
	// The partition table last, at both ends of the disk; wipefs then has
	// the kernel read it again.
	if out, err := e.run(ctx, "wipefs", "--all", d.Path); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("wipefs %s: %s", d.Path, strings.TrimSpace(string(out)))}
	}
	e.run(ctx, "udevadm", "settle", "--timeout=10")

	after, err := e.uses(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(after, func(a Disk) bool { return a.Name == name }) {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("%s disappeared while it was being erased: check its cable, and look again when it is back", name)}
	}
	for _, a := range after {
		if a.Name == name && (!a.Free() || a.Partitions > 0) {
			return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("%s still shows %d partitions and %d uses after wiping: look with lsblk %s", name, a.Partitions, len(a.UsedBy), d.Path)}
		}
	}
	return nil
}

// HandleErase is disks.erase: it wipes a disk whose contents are left
// over, after its name was typed again.
func (a *Actions) HandleErase(ctx context.Context, raw json.RawMessage) (any, error) {
	var args EraseArgs
	if err := rpc.DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if args.Disk == "" || args.Confirm != args.Disk {
		return nil, rpc.BadRequest("type the disk's name to confirm")
	}
	if err := a.erase.Erase(ctx, args.Disk); err != nil {
		return nil, err
	}
	a.Reader.Forget("/dev/" + args.Disk)
	a.Log.Warn("disk erased", "disk", args.Disk)
	return struct{}{}, nil
}

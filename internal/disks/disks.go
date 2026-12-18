// Package disks lists the physical disks of the machine: what they are, what
// each is used for (which pool and which part of it, which array, which
// mount), and what SMART says about their health.
//
// SMART is read only when someone asks, never in the background, and a disk
// that is asleep is not woken up for it (smartctl -n standby): a NAS full of
// spun-down disks stays quiet. Regular checks and self-tests are smartd's job.
package disks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Disk is one physical disk.
type Disk struct {
	Name   string `json:"name"`         // sda, nvme0n1
	Path   string `json:"path"`         // /dev/sda
	ID     string `json:"id,omitempty"` // the stable name in /dev/disk/by-id
	Model  string `json:"model,omitempty"`
	Serial string `json:"serial,omitempty"`
	Size   uint64 `json:"size"`
	// Transport is how it is connected: sata, sas, nvme, usb, virtio, ...
	Transport  string `json:"transport,omitempty"`
	Rotational bool   `json:"rotational"` // a spinning disk, not an SSD
	// Partitions counts the partitions on the disk, used or not.
	Partitions int   `json:"partitions,omitempty"`
	UsedBy     []Use `json:"used_by"`
	// Erasable: all that is on the disk is left over (a pool that is not
	// imported, a file system nobody mounted, unused partitions), so
	// disks.erase may wipe it.
	Erasable bool   `json:"erasable,omitempty"`
	SMART    *SMART `json:"smart,omitempty"`
}

// Use is one thing a disk, or a partition on it, is used for.
type Use struct {
	// Kind is pool, array, mount, swap, filesystem (unmounted), or mapper:
	// an LVM volume or unlocked LUKS device on it that nothing mounts.
	Kind string `json:"kind"`
	Name string `json:"name"` // tank, md0, /srv
	// Role is the disk's place in a pool: mirror-0, raidz1-0, cache, logs,
	// spares, or "" for a disk on its own.
	Role string `json:"role,omitempty"`
	// Imported is false for a disk of a pool that is not imported.
	Imported bool   `json:"imported,omitempty"`
	Device   string `json:"device"` // the partition (or the disk) in use
	// GUID is the vdev in an imported pool that this device is, as
	// pools.list gives it: what pools.replace takes, and how the panel finds
	// a pool's disk whatever path zpool knows it by (by-partuuid, as TrueNAS
	// makes pools, says nothing about the disk).
	GUID string `json:"guid,omitempty"`
}

// virtual are block devices that are not disks: ZFS volumes, compressed
// RAM, network block devices, RAM disks.
var virtual = regexp.MustCompile(`^(zd|zram|nbd|ram)[0-9]`)

type rawBlock struct {
	Name        string     `json:"name"`
	Path        string     `json:"path"`
	Type        string     `json:"type"`
	Size        uint64     `json:"size"`
	Model       *string    `json:"model"`
	Serial      *string    `json:"serial"`
	Tran        *string    `json:"tran"`
	Rota        bool       `json:"rota"`
	RO          bool       `json:"ro"`
	FSType      *string    `json:"fstype"`
	Label       *string    `json:"label"`
	Mountpoints []*string  `json:"mountpoints"`
	IDLink      *string    `json:"id-link"`
	Children    []rawBlock `json:"children"`
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

const lsblkColumns = "NAME,KNAME,PATH,TYPE,SIZE,MODEL,SERIAL,TRAN,ROTA,RM,RO,FSTYPE,LABEL,MOUNTPOINTS,ID-LINK"

// parseLsblk turns lsblk --json --tree output into disks with their uses
// as far as lsblk knows them: arrays, mounts, swap, and the pool a ZFS
// member partition belongs to.
func parseLsblk(out []byte) ([]Disk, error) {
	var doc struct {
		Blockdevices []rawBlock `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("lsblk --json: %w", err)
	}
	disks := []Disk{}
	for _, b := range doc.Blockdevices {
		if b.Type != "disk" || b.RO || virtual.MatchString(b.Name) {
			continue
		}
		d := Disk{
			Name: b.Name, Path: b.Path, ID: str(b.IDLink), Model: str(b.Model), Serial: str(b.Serial),
			Size: b.Size, Transport: str(b.Tran), Rotational: b.Rota, UsedBy: []Use{},
		}
		for _, c := range b.Children {
			if c.Type == "part" {
				d.Partitions++
			}
		}
		addUses(&d, b, b.Name)
		disks = append(disks, d)
	}
	sort.Slice(disks, func(i, j int) bool { return disks[i].Name < disks[j].Name })
	return disks, nil
}

// addUses records what b (the disk or a partition) is used for. device is
// the disk or partition b belongs to; deeper layers (an array, LUKS, LVM)
// count for the partition they sit on.
func addUses(d *Disk, b rawBlock, device string) {
	before := len(d.UsedBy)
	defer func() {
		// An LVM volume or an unlocked LUKS device holds its partition,
		// mounted or not.
		if (b.Type == "lvm" || b.Type == "crypt" || b.Type == "dm") && len(d.UsedBy) == before {
			d.UsedBy = append(d.UsedBy, Use{Kind: "mapper", Name: b.Name, Device: device})
		}
	}()
	switch fs := str(b.FSType); fs {
	case "zfs_member":
		d.UsedBy = append(d.UsedBy, Use{Kind: "pool", Name: str(b.Label), Device: device})
		return
	case "swap":
		d.UsedBy = append(d.UsedBy, Use{Kind: "swap", Name: "swap", Device: device})
		return
	}
	if strings.HasPrefix(b.Type, "raid") || b.Type == "linear" {
		d.UsedBy = append(d.UsedBy, Use{Kind: "array", Name: b.Name, Device: device})
		return
	}
	mounted := false
	for _, m := range b.Mountpoints {
		// /tmp and /var/tmp are scratch space of the system, not a use of a
		// disk worth naming (and a service with PrivateTmp sees them as bind
		// mounts from the system disk).
		if mp := str(m); mp != "" && mp != "[SWAP]" && mp != "/tmp" && mp != "/var/tmp" {
			d.UsedBy = append(d.UsedBy, Use{Kind: "mount", Name: mp, Device: device})
			mounted = true
		}
	}
	for _, c := range b.Children {
		next := device
		if c.Type == "part" {
			next = c.Name
		}
		addUses(d, c, next)
	}
	if !mounted && len(b.Children) == 0 && b.Type == "part" && str(b.FSType) != "" {
		// A filesystem nobody mounted: in use, as far as anyone can tell.
		d.UsedBy = append(d.UsedBy, Use{Kind: "filesystem", Name: str(b.FSType), Device: device})
	}
}

// addPoolRoles fills in, for disks in imported pools, which part of the
// pool they are (mirror-0, cache, ...) and the guid of their vdev. paths maps a vdev's device path,
// resolved to /dev/<name>, to the pool and role.
func addPoolRoles(disks []Disk, pools []zfs.Pool, resolve func(string) string) {
	type place struct{ pool, role, guid string }
	where := map[string]place{} // by partition or disk name
	for _, p := range pools {
		for _, top := range p.Vdevs {
			var walk func(v zfs.Vdev, role string)
			walk = func(v zfs.Vdev, role string) {
				if len(v.Children) == 0 {
					if v.Path != "" {
						where[filepath.Base(resolve(v.Path))] = place{p.Name, role, v.GUID}
					}
					return
				}
				for _, c := range v.Children {
					walk(c, role)
				}
			}
			role := ""
			if len(top.Children) > 0 {
				role = top.Name // mirror-0, raidz1-0, or the group: logs, cache, spares
			}
			walk(top, role)
		}
	}
	for i := range disks {
		for j, u := range disks[i].UsedBy {
			if u.Kind != "pool" {
				continue
			}
			if pl, ok := where[u.Device]; ok {
				disks[i].UsedBy[j].Name = pl.pool
				disks[i].UsedBy[j].Role = pl.role
				disks[i].UsedBy[j].Imported = true
				disks[i].UsedBy[j].GUID = pl.guid
			}
		}
	}
}

func resolveLink(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return p
	}
	return path
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, rpc.Unavailable("%s is not installed", name)
	}
	return out, err
}

// Reader lists disks, keeping SMART readings for a while: the overview asks
// every 30 seconds, and SMART need not be read that often.
type Reader struct {
	// MaxAge is how long a SMART reading is used before reading again.
	MaxAge time.Duration

	mu    sync.Mutex
	cache map[string]*SMART // by disk path
	now   func() time.Time
	smart func(ctx context.Context, path string) (*SMART, error)
}

// NewReader returns a Reader that keeps SMART readings for 10 minutes.
func NewReader() *Reader {
	return &Reader{MaxAge: 10 * time.Minute, cache: map[string]*SMART{}, now: time.Now, smart: ReadSMART}
}

// List returns every disk with its uses and SMART health.
func (r *Reader) List(ctx context.Context) ([]Disk, error) {
	disks, err := Uses(ctx)
	if err != nil {
		return nil, err
	}
	r.addSMART(ctx, disks)
	return disks, nil
}

// Uses returns every disk with what it is used for, read now, without
// SMART: what to check just before a disk is given to a pool.
func Uses(ctx context.Context) ([]Disk, error) {
	out, err := run(ctx, "lsblk", "--json", "--bytes", "--tree", "-o", lsblkColumns)
	if err != nil {
		return nil, err
	}
	disks, err := parseLsblk(out)
	if err != nil {
		return nil, err
	}
	pools, err := zfs.ListPools(ctx)
	var missing *rpc.Error
	if err != nil && !(errors.As(err, &missing) && missing.Code == rpc.CodeUnavailable) {
		return nil, err // a disk's pool role must not go unnoticed
	}
	addPoolRoles(disks, pools, resolveLink)
	for i := range disks {
		disks[i].Erasable = disks[i].leftovers()
	}
	return disks, nil
}

// leftovers reports whether all that is on the disk is left over: a pool
// that is not imported (exported or destroyed), a file system nobody
// mounted, or partitions nothing uses.
func (d Disk) leftovers() bool {
	if len(d.UsedBy) == 0 {
		return d.Partitions > 0
	}
	for _, u := range d.UsedBy {
		if !(u.Kind == "pool" && !u.Imported || u.Kind == "filesystem") {
			return false
		}
	}
	return true
}

// Free reports whether nothing uses the disk: no pool (imported or not),
// array, mount, swap or file system on it or its partitions.
func (d Disk) Free() bool { return len(d.UsedBy) == 0 }

// Forget drops the SMART reading of a disk, so the next List reads it again
// (after starting a self-test, say).
func (r *Reader) Forget(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.cache, path)
}

func (r *Reader) addSMART(ctx context.Context, disks []Disk) {
	var wg sync.WaitGroup
	for i := range disks {
		r.mu.Lock()
		cached, ok := r.cache[disks[i].Path]
		r.mu.Unlock()
		if ok && r.now().Sub(time.Unix(cached.Read, 0)) < r.MaxAge {
			disks[i].SMART = cached
			continue
		}
		wg.Add(1)
		go func(d *Disk) {
			defer wg.Done()
			s, err := r.smart(ctx, d.Path)
			if err != nil {
				s = &SMART{Error: err.Error()}
			}
			s.Read = r.now().Unix()
			r.mu.Lock()
			if s.Standby && r.cache[d.Path] != nil {
				// Asleep: show what was read while it was awake.
				prev := *r.cache[d.Path]
				prev.Standby = true
				s = &prev
			}
			r.cache[d.Path] = s
			r.mu.Unlock()
			d.SMART = s
		}(&disks[i])
	}
	wg.Wait()
}

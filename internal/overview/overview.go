// Package overview builds the first screen of byonas, which answers one
// question: is my data safe? It turns raw state into that answer, the list of
// things that need attention, and notes that are good to know but not a
// problem.
//
// ZFS is recommended, not required. Without it the overview watches mdadm
// arrays and plain filesystems, and says what ZFS would add.
package overview

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/alerts"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/cloudsync"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/dyndns"
	"github.com/gsid-nl/byonas/internal/hardware"
	"github.com/gsid-nl/byonas/internal/mdraid"
	"github.com/gsid-nl/byonas/internal/mounts"
	"github.com/gsid-nl/byonas/internal/nextcloud"
	"github.com/gsid-nl/byonas/internal/offsite"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/stacks"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/internal/updates"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// ScrubDays is how old the last scrub of a pool may get. Debian's zfsutils
// scrubs every pool on the second Sunday of each month, so a gap of more than
// 40 days means scrubs are not happening.
const ScrubDays = 40

// FullPercent is where a pool or filesystem starts to need attention. ZFS
// slows down and fragments as a pool fills up, a full pool cannot take
// snapshots, and any full filesystem stops services that write to it.
const FullPercent = 80

// Overview is what /api/overview returns.
type Overview struct {
	Safe        bool         `json:"safe"`
	Attention   []string     `json:"attention"`
	Notes       []string     `json:"notes"`
	System      system.Info  `json:"system"`
	Pools       []Pool       `json:"pools"`
	Arrays      []Array      `json:"arrays"`
	Filesystems []Filesystem `json:"filesystems"`
	// Apps counts the compose stacks; nil without Docker.
	Apps *Apps `json:"apps,omitempty"`
	// Hardware is the processor and graphics chips; nil when unknown.
	Hardware *hardware.Info `json:"hardware,omitempty"`
}

// Apps is how many apps there are and how many run.
type Apps struct {
	Total   int `json:"total"`
	Running int `json:"running"`
}

// Pool is a zfs.Pool with the share in use worked out.
type Pool struct {
	zfs.Pool
	UsedPercent int `json:"used_percent"`
}

// Array is an mdraid.Array with its state in a word: ok, degraded, inactive.
type Array struct {
	mdraid.Array
	State string `json:"state"`
}

// Filesystem is a mounts.Filesystem with the share in use worked out.
type Filesystem struct {
	mounts.Filesystem
	UsedPercent int `json:"used_percent"`
}

// Input is everything the overview is built from. Each Err is the error from
// reading that part, if any: the overview still renders, with the error as
// something to look at.
type Input struct {
	Now            time.Time
	System         system.Info
	Pools          []zfs.Pool
	PoolsErr       error
	Arrays         []mdraid.Array
	ArraysErr      error
	Filesystems    []mounts.Filesystem
	FilesystemsErr error
	// Datasets and Snapshots, for the automatic snapshot schedule; read
	// only when there are pools.
	Datasets     []zfs.Dataset
	Snapshots    []zfs.Snapshot
	SnapshotsErr error
	// SnapshotStatus is the timer's state; nil when unknown.
	SnapshotStatus *schedule.Status
	Disks          []disks.Disk
	DisksErr       error
	Stacks         []stacks.Stack
	StacksErr      error
	// Alerts is the mail setup; nil when unknown.
	Alerts *alerts.Status
	// Hardware is the processor and graphics chips; nil when unknown.
	Hardware *hardware.Info
	// Cert is the Let's Encrypt certificate; nil when unknown.
	Cert *certs.Status
	// Name is the name that follows the house's address (dynamic DNS); nil
	// when unknown.
	Name *dyndns.Status
	// Backups are the other machines that back up to the NAS; nil when
	// unknown.
	Backups *backup.Status
	// CloudSync is the cloud sync tasks; nil when unknown.
	CloudSync *cloudsync.Status
	// Offsite is the off-site copy of the NAS; nil when unknown.
	Offsite *offsite.Status
	// Nextcloud is how Nextcloud is, when byonas set it up; nil when
	// unknown.
	Nextcloud *nextcloud.Status
	// Byonas is byonas's own version and the newest release; nil when
	// unknown.
	Byonas *updates.SelfStatus
}

// Build makes the overview.
func Build(in Input) Overview {
	o := Overview{
		System:      in.System,
		Attention:   []string{},
		Notes:       []string{},
		Pools:       []Pool{},
		Arrays:      []Array{},
		Filesystems: []Filesystem{},
	}
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	o.addPools(in.Pools, in.Datasets, in.PoolsErr, now)
	if in.PoolsErr == nil && len(in.Pools) > 0 {
		o.addSnapshots(in, now)
	}
	o.addDisks(in.Disks, in.DisksErr)
	o.addStacks(in.Stacks, in.StacksErr)
	o.addArrays(in.Arrays, in.ArraysErr)
	o.addFilesystems(in.Filesystems, in.FilesystemsErr)
	if in.Cert != nil {
		// No domain in /etc/hosts: the name of the HTTPS certificate is
		// the full name, when it is this host's.
		if h := strings.ToLower(in.System.Hostname); o.System.FQDN == "" && h != "" && strings.HasPrefix(strings.ToLower(in.Cert.Host), h+".") {
			o.System.FQDN = in.Cert.Host
		}
		attention, notes := certNotes(now, in.Cert)
		o.Attention = append(o.Attention, attention...)
		o.Notes = append(o.Notes, notes...)
	}
	if n := nameStuck(now, in.Name); n != "" {
		o.Attention = append(o.Attention, n)
	}
	if in.Alerts != nil {
		o.Notes = append(o.Notes, in.Alerts.Notes()...)
	}
	o.addBackups(in.Backups, now)
	o.addCloudSync(in.CloudSync)
	o.addOffsite(in.Offsite, now)
	o.addNextcloud(in.Nextcloud, now)
	o.addHardware(in.Hardware)
	if in.Byonas != nil && in.Byonas.Newest != "" {
		o.Notes = append(o.Notes, fmt.Sprintf("byonas %s is available. Update it on the System page, under Updates.", in.Byonas.Newest))
	}
	o.Safe = len(o.Attention) == 0
	return o
}

// addBackups: a machine that has not backed up for Overdue needs
// attention, one that is late is a note.
func (o *Overview) addBackups(st *backup.Status, now time.Time) {
	if st == nil {
		return
	}
	for _, m := range st.Machines {
		switch m.State {
		case backup.StateOverdue:
			o.Attention = append(o.Attention, BackupLate(m, now)+".")
		case backup.StateLate:
			o.Notes = append(o.Notes, BackupLate(m, now)+".")
		case backup.StateError:
			o.Notes = append(o.Notes, "The backups of "+m.Name+" could not be read: "+m.Error)
		}
	}
}

// addOffsite: no off-site copy at all is a note; one older than Overdue
// needs attention, a late or failed one is a note. While the first copy is
// made, which can take days, it is only a note.
func (o *Overview) addOffsite(st *offsite.Status, now time.Time) {
	switch {
	case st == nil:
	case st.Config == nil:
		if len(st.Datasets) > 0 {
			o.Notes = append(o.Notes, "There is no off-site copy of this NAS: a fire, a theft or a lost pool would take everything on it. Set one up under Backups.")
		}
	case FirstOffsite(st):
		o.Notes = append(o.Notes, "The first off-site copy is being made.")
	case st.State == offsite.StateOverdue:
		o.Attention = append(o.Attention, OffsiteLate(st, now))
	case st.State == offsite.StateLate:
		o.Notes = append(o.Notes, OffsiteLate(st, now))
	case st.Last != nil && !st.Last.OK && !st.Last.Stopped:
		o.Notes = append(o.Notes, "The last off-site copy did not succeed: "+st.Last.Error+".")
	}
}

// FirstOffsite: the first off-site copy is being made.
func FirstOffsite(st *offsite.Status) bool {
	return st.Running && st.LastOK == nil
}

// OffsiteLate says how old the off-site copy is, and why the last run
// failed.
func OffsiteLate(st *offsite.Status, now time.Time) string {
	s := "The off-site copy has not been made yet, " + ago(now.Sub(st.Config.Created)) + " after it was set up"
	if st.LastOK != nil {
		s = "The off-site copy is " + ago(now.Sub(st.LastOK.End)) + " old"
	}
	if st.Last != nil && !st.Last.OK && st.Last.Error != "" {
		return s + ": the last run failed: " + st.Last.Error + "."
	}
	return s + "."
}

// addCloudSync: a cloud sync task whose last run failed needs attention.
func (o *Overview) addCloudSync(st *cloudsync.Status) {
	if st == nil {
		return
	}
	for _, t := range st.Tasks {
		if t.Result == "failed" {
			o.Attention = append(o.Attention, SyncFailed(t))
		}
	}
}

// SyncFailed says that the last run of a cloud sync task failed, and why.
func SyncFailed(t cloudsync.TaskStatus) string {
	s := "Cloud sync " + SyncName(t) + " failed"
	if t.Error != "" {
		return s + ": " + t.Error
	}
	return s + ". See its log under System > Services: " + t.Unit + "."
}

// SyncName is how the page names a task: its name, or the unit of one set
// up by hand.
func SyncName(t cloudsync.TaskStatus) string {
	if t.Manual {
		return strings.TrimSuffix(t.Unit, ".service")
	}
	return t.Name
}

// BackupLate says how long a machine has not backed up.
func BackupLate(m backup.Machine, now time.Time) string {
	if m.Last == nil {
		return fmt.Sprintf("%s has not made its first backup, %s after it was added", m.Name, ago(now.Sub(m.Created)))
	}
	return fmt.Sprintf("%s has not backed up for %s", m.Name, ago(now.Sub(m.Last.Time)))
}

// CronLate is how long Nextcloud's background jobs can stay away: cron
// runs them every 5 minutes.
const CronLate = time.Hour

// addNextcloud: what occ says, as notes. A stopped Nextcloud says nothing:
// the Apps list shows that, and it can be meant.
func (o *Overview) addNextcloud(st *nextcloud.Status, now time.Time) {
	if st == nil || st.Health == nil || !st.Health.Running {
		return
	}
	h := st.Health
	switch {
	case h.Error != "":
		o.Notes = append(o.Notes, "Nextcloud runs but does not answer: "+h.Error)
	case h.Maintenance:
		o.Notes = append(o.Notes, "Nextcloud is in maintenance mode: nobody can use it until it is switched off (occ maintenance:mode --off), unless an update is still busy.")
	case h.NeedsUpgrade:
		o.Notes = append(o.Notes, "Nextcloud waits for its database upgrade: the update did not finish. Its logs are under Cloud, Nextcloud.")
	case h.LastCron == 0:
		o.Notes = append(o.Notes, "Nextcloud's background jobs have never run: look at its logs under Cloud, Nextcloud.")
	case now.Sub(time.Unix(h.LastCron, 0)) > CronLate:
		o.Notes = append(o.Notes, fmt.Sprintf("Nextcloud's background jobs last ran %s ago: look at its logs under Cloud, Nextcloud.", ago(now.Sub(time.Unix(h.LastCron, 0)))))
	}
}

func ago(d time.Duration) string {
	if h := int(d.Hours()); h == 1 {
		return "1 hour"
	} else if h < 48 {
		return fmt.Sprintf("%d hours", h)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

// noRoom: nothing more fits in the pool. It then never shows as 100% full:
// ZFS keeps a few percent to itself, so that removing something always works.
func noRoom(pool string, datasets []zfs.Dataset) bool {
	i := slices.IndexFunc(datasets, func(d zfs.Dataset) bool { return d.Name == pool })
	return i >= 0 && datasets[i].Available == 0
}

func (o *Overview) addPools(pools []zfs.Pool, datasets []zfs.Dataset, err error, now time.Time) {
	var rpcErr *rpc.Error
	switch {
	case errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeUnavailable:
		// A choice, not a fault: say what is missing and move on.
		o.Notes = append(o.Notes, "ZFS is not installed. Nothing checks your files for silent corruption, and there are no snapshots to go back to.")
		return
	case err != nil:
		o.Attention = append(o.Attention, "The ZFS pools could not be read: "+err.Error())
		return
	case len(pools) == 0:
		o.Notes = append(o.Notes, "ZFS is installed, but there are no pools yet.")
	}
	for _, p := range pools {
		v := Pool{Pool: p, UsedPercent: percent(p.Alloc, p.Size)}
		if p.Health != "ONLINE" {
			msg := fmt.Sprintf("Pool %s is %s.", p.Name, p.Health)
			if p.Message != "" {
				msg += " " + p.Message
			}
			if p.Health == zfs.Suspended {
				msg += fmt.Sprintf(" ZFS stopped writing to it, and apps that use it hang. Connect its disks again, then run: zpool clear %s.", p.Name)
			}
			o.Attention = append(o.Attention, msg)
		}
		if p.Errors > 0 {
			o.Attention = append(o.Attention, fmt.Sprintf("Pool %s has permanent data errors: zpool status -v %s lists the damaged files.", p.Name, p.Name))
		}
		walkLeaves(p.Vdevs, func(d zfs.Vdev) {
			if d.Read+d.Write+d.Checksum > 0 {
				o.Attention = append(o.Attention, fmt.Sprintf("Pool %s: %s has %d read, %d write and %d checksum errors.", p.Name, d.Name, d.Read, d.Write, d.Checksum))
			}
		})
		if zfs.OnFiles(p.Vdevs) {
			o.Notes = append(o.Notes, fmt.Sprintf("Pool %s is built on files, not disks: fine for testing, no protection for real data.", p.Name))
		}
		o.addScan(p, now)
		switch {
		case noRoom(p.Name, datasets):
			v.UsedPercent = 100
			o.Attention = append(o.Attention, fmt.Sprintf("Pool %s is full: nothing can be written to it, and no snapshot made. Remove snapshots you can miss first: what is in one stays on the disks, also after you delete the file.", p.Name))
		case v.UsedPercent >= FullPercent:
			o.Attention = append(o.Attention, fmt.Sprintf("Pool %s is %d%% full.", p.Name, v.UsedPercent))
		}
		o.Pools = append(o.Pools, v)
	}
}

func (o *Overview) addScan(p zfs.Pool, now time.Time) {
	s := p.Scan
	switch {
	case s == nil:
		o.Notes = append(o.Notes, fmt.Sprintf("Pool %s has never been scrubbed.", p.Name))
	case s.State == "SCANNING":
		what := "scrubbed"
		if s.Function == "RESILVER" {
			what = "resilvered (rebuilt onto a new disk)"
		}
		o.Notes = append(o.Notes, fmt.Sprintf("Pool %s is being %s: %d%% done.", p.Name, what, percent(s.Examined, s.ToExamine)))
	case s.Function != "SCRUB":
		// The last scan was a resilver; zpool keeps no date for the scrub
		// before it.
	case s.Errors > 0:
		o.Attention = append(o.Attention, fmt.Sprintf("The last scrub of pool %s found %d errors.", p.Name, s.Errors))
	case s.State == "CANCELED":
		o.Notes = append(o.Notes, fmt.Sprintf("The last scrub of pool %s was stopped before it finished.", p.Name))
	default:
		if days := int(now.Sub(time.Unix(s.End, 0)).Hours() / 24); days > ScrubDays {
			o.Attention = append(o.Attention, fmt.Sprintf("Pool %s was last scrubbed %d days ago. A monthly scrub finds damage while the other copies are still good.", p.Name, days))
		}
	}
}

func (o *Overview) addStacks(list []stacks.Stack, err error) {
	var rpcErr *rpc.Error
	switch {
	case errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeUnavailable:
		return // no Docker: apps are optional
	case err != nil:
		o.Attention = append(o.Attention, "The apps could not be read: "+err.Error())
		return
	}
	o.Apps = &Apps{}
	for _, s := range list {
		o.Apps.Total++
		if s.State == "running" || s.State == "partial" {
			o.Apps.Running++
		}
		for _, p := range s.Problems {
			o.Attention = append(o.Attention, fmt.Sprintf("App %s: %s.", s.Name, p))
		}
	}
}

func (o *Overview) addDisks(list []disks.Disk, err error) {
	if err != nil {
		o.Attention = append(o.Attention, "The disks could not be read: "+err.Error())
		return
	}
	attention, notes := disks.Check(list)
	o.Attention = append(o.Attention, attention...)
	o.Notes = append(o.Notes, notes...)
}

func (o *Overview) addSnapshots(in Input, now time.Time) {
	if in.SnapshotsErr != nil {
		o.Attention = append(o.Attention, "The datasets and snapshots could not be read: "+in.SnapshotsErr.Error())
		return
	}
	attention, notes := schedule.Check(now, in.Datasets, in.Snapshots, in.SnapshotStatus)
	o.Attention = append(o.Attention, attention...)
	o.Notes = append(o.Notes, notes...)
}

// walkLeaves calls fn for every disk in a pool layout.
func walkLeaves(vdevs []zfs.Vdev, fn func(zfs.Vdev)) {
	for _, v := range vdevs {
		if len(v.Children) == 0 {
			fn(v)
		} else {
			walkLeaves(v.Children, fn)
		}
	}
}

func (o *Overview) addArrays(arrays []mdraid.Array, err error) {
	if err != nil {
		o.Attention = append(o.Attention, "The RAID arrays could not be read: "+err.Error())
		return
	}
	for _, a := range arrays {
		v := Array{Array: a, State: "ok"}
		switch {
		case !a.Active:
			v.State = "inactive"
			o.Attention = append(o.Attention, fmt.Sprintf("Array %s is not running.", a.Name))
		case a.Degraded():
			v.State = "degraded"
			msg := fmt.Sprintf("Array %s is degraded: %d of %d disks working", a.Name, a.Working, a.Disks)
			if a.Sync == "recovery" {
				msg += fmt.Sprintf(", rebuilding (%.1f%%)", a.Progress)
			}
			o.Attention = append(o.Attention, msg+".")
		case a.Failed > 0:
			// Still complete, but a failed member is waiting to be replaced.
			o.Attention = append(o.Attention, fmt.Sprintf("Array %s has a failed disk.", a.Name))
		case a.Sync != "":
			o.Notes = append(o.Notes, fmt.Sprintf("Array %s: %s at %.1f%%.", a.Name, a.Sync, a.Progress))
		}
		o.Arrays = append(o.Arrays, v)
	}
}

func (o *Overview) addFilesystems(fss []mounts.Filesystem, err error) {
	if err != nil {
		o.Attention = append(o.Attention, "The filesystems could not be read: "+err.Error())
		return
	}
	for _, fs := range fss {
		// Like df, so the numbers match: the share of what users can ever
		// use (blocks reserved for root count as not available), rounded up.
		v := Filesystem{Filesystem: fs, UsedPercent: percentUp(fs.Used, fs.Used+fs.Free)}
		if v.UsedPercent >= FullPercent {
			o.Attention = append(o.Attention, fmt.Sprintf("Filesystem %s is %d%% full.", fs.Mount, v.UsedPercent))
		}
		o.Filesystems = append(o.Filesystems, v)
	}
}

// addHardware notes a processor close to its limit (it slows itself down
// there, and a machine that runs that hot for long can crash), and memory
// that is nearly used up.
func (o *Overview) addHardware(hw *hardware.Info) {
	o.Hardware = hw
	if hw == nil {
		return
	}
	// Short of memory: the kernel then swaps or stops programs. The ZFS
	// cache is not in Available, but gives memory back, so it counts.
	if m := hw.Memory; m.Total > 0 && (m.Available+m.ZFS)*10 < m.Total {
		o.Notes = append(o.Notes, fmt.Sprintf("Memory is nearly used up: %d%% is still free to use. Apps may slow down or be stopped.", (m.Available+m.ZFS)*100/m.Total))
	}
	if hw.CPU.Temp == nil || hw.CPU.High == 0 {
		return
	}
	if t := *hw.CPU.Temp; t >= hw.CPU.High-5 {
		o.Notes = append(o.Notes, fmt.Sprintf("The processor runs at %.0f °C, close to its limit of %.0f °C: check the fans and the airflow.", t, hw.CPU.High))
	}
}

func percent(part, whole uint64) int {
	if whole == 0 {
		return 0
	}
	return int(part * 100 / whole)
}

func percentUp(part, whole uint64) int {
	if whole == 0 {
		return 0
	}
	return int((part*100 + whole - 1) / whole)
}

// certNotes warns when byonasd fails to renew the HTTPS certificate in time.
// It renews 30 days before the end and tries again every day: a certificate
// that is fine, or a first failure, is nothing to say anything about.
func certNotes(now time.Time, c *certs.Status) (attention, notes []string) {
	if c.Host == "" {
		return nil, nil
	}
	failed := ""
	if c.Last != nil && !c.Last.OK && !c.Running {
		failed = " Renewing failed: " + c.Last.Message + "; byonasd tries again within a day."
	}
	if c.Cert == nil || !slices.Contains(c.Cert.Names, c.Host) {
		if failed != "" {
			notes = append(notes, "There is no certificate for "+c.Host+" yet."+failed)
		}
		return nil, notes
	}
	days := int(time.Unix(c.Cert.NotAfter, 0).Sub(now).Hours() / 24)
	switch {
	case days < 0:
		attention = append(attention, "The HTTPS certificate for "+c.Host+" has expired: browsers refuse the page by that name and passkeys stop working."+failed)
	case days < 7:
		attention = append(attention, fmt.Sprintf("The HTTPS certificate for %s ends in %d days.%s", c.Host, days, failed))
	case days < 21 && failed != "":
		notes = append(notes, fmt.Sprintf("The HTTPS certificate for %s is valid for %d more days.%s", c.Host, days, failed))
	}
	return attention, notes
}

// nameStuck: the name of the house no longer follows its address. An hour
// without internet is not worth a line.
func nameStuck(now time.Time, n *dyndns.Status) string {
	if n == nil || n.Error == "" || now.Sub(time.Unix(n.Since, 0)) < 24*time.Hour {
		return ""
	}
	return fmt.Sprintf("%s no longer follows your address on the internet: %s. When your provider changes that address, devices outside cannot find home.", n.Host, n.Error)
}

package overview

import (
	"fmt"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/alerts"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/offsite"
	"github.com/gsid-nl/byonas/internal/schedule"
)

// MailPercent is how full a pool gets before byonas mails about it. The
// alert stays open until the pool is back under HoldPercent, so a pool
// around the line does not mail every hour.
const (
	MailPercent = 90
	HoldPercent = 85
)

// DiskWarningAfter is how long a disk shows warnings before they are
// mailed: a passing warning, or a self-test that fails once, mails nobody.
const DiskWarningAfter = 72 * time.Hour

// SnapshotsAfter is how long automatic snapshots have to be stopped before
// that is mailed: one failed hourly run is not worth a mail.
const SnapshotsAfter = 3 * time.Hour

// Critical is what byonas mails about itself, because nothing else does:
// a pool over MailPercent full, automatic snapshots that stopped, and a
// disk that shows warnings or says it will fail. The rest of what the
// overview finds stays on the overview. The parts that could not be read
// come back as unknown, so their alerts are not taken as solved.
func Critical(in Input) alerts.Check {
	var c alerts.Check
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	if in.PoolsErr != nil {
		c.Unknown = append(c.Unknown, "pool-full:", "snapshots")
	}
	for _, p := range in.Pools {
		pct := percent(p.Alloc, p.Size)
		subject := fmt.Sprintf("Pool %s is %d%% full", p.Name, pct)
		if noRoom(p.Name, in.Datasets) {
			pct, subject = 100, fmt.Sprintf("Pool %s is full", p.Name)
		}
		if pct < HoldPercent {
			continue
		}
		c.Findings = append(c.Findings, alerts.Finding{
			Key: "pool-full:" + p.Name, Subject: subject, Hold: pct < MailPercent,
			Text: subject + ". ZFS slows down as a pool fills up, and a full pool takes no new files or snapshots. Remove snapshots or files that are no longer needed, or add disks.",
		})
	}

	if in.PoolsErr == nil && len(in.Pools) > 0 {
		if in.SnapshotsErr != nil {
			c.Unknown = append(c.Unknown, "snapshots")
		} else if why := schedule.Stopped(now, in.Datasets, in.Snapshots, in.SnapshotStatus); len(why) > 0 {
			c.Findings = append(c.Findings, alerts.Finding{Key: "snapshots", Subject: "Automatic snapshots have stopped",
				Text: strings.Join(why, "\n\n"), After: SnapshotsAfter})
		}
	}

	if in.DisksErr != nil {
		c.Unknown = append(c.Unknown, "disk:")
	}
	for _, d := range in.Disks {
		id := d.Serial
		if id == "" {
			id = d.Name
		}
		s := d.SMART
		if s == nil || !s.Available {
			// Asleep (not woken up for this), or SMART not read: what it
			// said before still holds.
			c.Unknown = append(c.Unknown, "disk:"+id)
			continue
		}
		var why []string
		after := DiskWarningAfter
		if !s.Passed {
			why = append(why, "It says it is about to fail. Copy what only it holds and replace it.")
			after = 0
		}
		for _, p := range s.Problems {
			why = append(why, p+".")
		}
		if t := s.LastTest; t != nil && !t.Passed && s.Testing == 0 {
			why = append(why, "Its last self-test failed: "+t.Status+".")
		}
		if len(why) == 0 {
			continue
		}
		name := disks.Label(d)
		c.Findings = append(c.Findings, alerts.Finding{Key: "disk:" + id, Subject: "Disk " + name + " shows warnings",
			Text: "Disk " + name + ":\n\n" + strings.Join(why, "\n"), After: after})
	}
	if in.Backups == nil {
		c.Unknown = append(c.Unknown, "backup:")
	} else {
		for _, m := range in.Backups.Machines {
			switch m.State {
			case backup.StateOverdue:
				c.Findings = append(c.Findings, alerts.Finding{Key: "backup:" + m.Name, Subject: "No backup of " + m.Name,
					Text: BackupLate(m, now) + ". Its files are only on the machine itself until it backs up again. Check that the machine is on and that its backup runs."})
			case backup.StateError:
				c.Unknown = append(c.Unknown, "backup:"+m.Name)
			}
		}
	}
	switch st := in.Offsite; {
	case st == nil:
		c.Unknown = append(c.Unknown, "offsite")
	case st.Config != nil && st.State == offsite.StateOverdue && !FirstOffsite(st):
		c.Findings = append(c.Findings, alerts.Finding{Key: "offsite", Subject: "No recent off-site copy",
			Text: OffsiteLate(st, now) + "\n\nIf the NAS is lost now, so are the changes since. See Backups > Off-site copy."})
	}
	if in.CloudSync == nil {
		c.Unknown = append(c.Unknown, "sync:")
	} else {
		for _, t := range in.CloudSync.Tasks {
			if t.Result == "failed" {
				c.Findings = append(c.Findings, alerts.Finding{Key: "sync:" + SyncName(t), Subject: "Cloud sync " + SyncName(t) + " failed",
					Text: SyncFailed(t) + "\n\nThe files on the NAS and in the cloud are no longer in step until a run succeeds."})
			}
		}
	}
	return c
}

package schedule

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Unit is the systemd service (and timer) that runs the schedule.
const Unit = "byonas-snapshots"

// Status is how the timer that runs the schedule is doing.
type Status struct {
	TimerActive bool `json:"timer_active"`
	LastFailed  bool `json:"last_failed"` // the last run exited with an error
}

// ReadStatus asks systemd about the timer and its last run.
func ReadStatus(ctx context.Context) (Status, error) {
	cmd := exec.CommandContext(ctx, "systemctl", "show", "--property=ActiveState,Result", Unit+".timer", Unit+".service")
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return Status{}, rpc.Unavailable("systemctl is not installed")
	}
	if err != nil {
		return Status{}, fmt.Errorf("systemctl show: %w", err)
	}
	return parseStatus(out), nil
}

// parseStatus reads systemctl show output for the timer, then the service,
// separated by an empty line.
func parseStatus(out []byte) Status {
	var units []map[string]string
	cur := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			if len(cur) > 0 {
				units = append(units, cur)
				cur = map[string]string{}
			}
			continue
		}
		cur[k] = v
	}
	if len(cur) > 0 {
		units = append(units, cur)
	}
	var s Status
	if len(units) > 0 {
		s.TimerActive = units[0]["ActiveState"] == "active"
	}
	if len(units) > 1 {
		r := units[1]["Result"]
		s.LastFailed = r != "" && r != "success"
	}
	return s
}

var periods = map[string]time.Duration{
	"hourly":  time.Hour,
	"daily":   24 * time.Hour,
	"weekly":  7 * 24 * time.Hour,
	"monthly": 31 * 24 * time.Hour,
}

// Scheduled returns the datasets with a schedule byonas can read: the only
// ones whose snapshots Check looks at.
func Scheduled(datasets []zfs.Dataset) []string {
	var names []string
	for _, d := range datasets {
		if sch, err := Parse(d.Schedule.Value); err == nil && len(sch) > 0 {
			names = append(names, d.Name)
		}
	}
	return names
}

// Check says what is wrong with automatic snapshots (attention) and what is
// good to know (notes). status is nil when systemd could not be asked.
func Check(now time.Time, datasets []zfs.Dataset, snaps []zfs.Snapshot, status *Status) (attention, notes []string) {
	unreadable, stopped, notes := check(now, datasets, snaps, status)
	return append(unreadable, stopped...), notes
}

// Stopped is what Check says about automatic snapshots not being taken:
// the timer is off, the last run failed, or datasets have fallen behind
// their schedule. Empty when they are taken as planned.
func Stopped(now time.Time, datasets []zfs.Dataset, snaps []zfs.Snapshot, status *Status) []string {
	_, stopped, _ := check(now, datasets, snaps, status)
	return stopped
}

func check(now time.Time, datasets []zfs.Dataset, snaps []zfs.Snapshot, status *Status) (unreadable, stopped, notes []string) {
	newest := map[string]int64{} // dataset@kind
	for _, s := range snaps {
		for _, k := range Kinds {
			key := s.Dataset + "@" + k
			if strings.HasPrefix(s.Snapshot, prefix(k)) && s.Created > newest[key] {
				newest[key] = s.Created
			}
		}
	}

	scheduled := 0
	var overdue []string
	for _, d := range datasets {
		sch, err := Parse(d.Schedule.Value)
		if err != nil {
			scheduled++ // meant to have one: no "no schedule" note
			// Once, where it is set, not on every dataset that inherits it.
			if d.Schedule.Source == "local" {
				unreadable = append(unreadable, fmt.Sprintf("Dataset %s has a snapshot schedule byonas cannot read: %v.", d.Name, err))
			}
			continue
		}
		if len(sch) == 0 {
			continue
		}
		scheduled++
		kind := shortest(sch)
		last, ok := newest[d.Name+"@"+kind]
		if age := now.Sub(time.Unix(last, 0)); ok && age > 2*periods[kind]+time.Hour {
			overdue = append(overdue, fmt.Sprintf("%s (newest %s snapshot %s old)", d.Name, kind, ageText(age)))
		}
	}

	if scheduled == 0 {
		if len(datasets) > 0 {
			notes = append(notes, "No dataset has automatic snapshots. A schedule on a pool covers every dataset in it.")
		}
		return unreadable, nil, notes
	}
	if status != nil && !status.TimerActive {
		stopped = append(stopped, "Automatic snapshots are not being taken: "+Unit+".timer is not running. systemctl enable --now "+Unit+".timer starts it.")
	}
	if status != nil && status.LastFailed {
		stopped = append(stopped, "The last automatic snapshot run failed. journalctl -u "+Unit+" says why.")
	}
	switch {
	case len(overdue) > 3:
		stopped = append(stopped, fmt.Sprintf("Automatic snapshots have stopped for %d datasets, among them %s.", len(overdue), overdue[0]))
	case len(overdue) > 0:
		stopped = append(stopped, "Automatic snapshots have stopped for "+strings.Join(overdue, ", ")+".")
	}
	return unreadable, stopped, notes
}

func shortest(s Schedule) string {
	for _, k := range Kinds {
		if s[k] > 0 {
			return k
		}
	}
	return ""
}

func ageText(d time.Duration) string {
	if h := int(d.Hours()); h < 48 {
		return fmt.Sprintf("%d hours", h)
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

type system struct{}

func (system) ListDatasets(ctx context.Context) ([]zfs.Dataset, error) { return zfs.ListDatasets(ctx) }
func (system) ListSnapshots(ctx context.Context) ([]zfs.Snapshot, error) {
	return zfs.ListSnapshots(ctx)
}
func (system) TakeSnapshots(ctx context.Context, names []string) error {
	return zfs.TakeSnapshots(ctx, names)
}
func (system) Destroy(ctx context.Context, name string, recursive bool) error {
	return zfs.Destroy(ctx, name, recursive)
}

// System is the ZFS of this machine.
var System ZFS = system{}

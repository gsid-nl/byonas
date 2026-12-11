// Package schedule takes and prunes automatic snapshots.
//
// The schedule of a dataset is the ZFS user property byonas:snapshots, for
// example "hourly=24,daily=14,weekly=8,monthly=12": how many snapshots of
// each kind to keep. ZFS inherits it to the datasets inside, so setting it on
// a pool's root covers everything; "off" turns it off for a subtree. No
// database: the schedule lives with the data, and zfs get shows it.
//
// A systemd timer runs byonasd -snapshot-run every hour. It takes a snapshot
// of a kind when the dataset has none of that kind from the current hour,
// day, ISO week or month, so a run that was missed (machine off) is made up
// at the next one. Only snapshots named byonas-<kind>-... are ever pruned;
// snapshots someone made by hand are left alone.
package schedule

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/zfs"
)

// Property is the ZFS user property that holds a dataset's schedule.
const Property = zfs.ScheduleProperty

// Kinds are the kinds of automatic snapshot, shortest period first.
var Kinds = []string{"hourly", "daily", "weekly", "monthly"}

// MaxKeep caps how many snapshots of one kind a schedule may keep.
const MaxKeep = 1000

// Schedule is how many snapshots of each kind to keep. Empty: none.
type Schedule map[string]int

// Parse reads a property value. "" and "-" (not set) and "off" are an empty
// schedule.
func Parse(s string) (Schedule, error) {
	sch := Schedule{}
	s = strings.TrimSpace(s)
	if s == "" || s == "-" || s == "off" {
		return sch, nil
	}
	for _, part := range strings.Split(s, ",") {
		kind, n, ok := strings.Cut(strings.TrimSpace(part), "=")
		keep, err := strconv.Atoi(n)
		switch {
		case !ok || !known(kind):
			return nil, fmt.Errorf("unknown snapshot kind in %q: use %s", part, strings.Join(Kinds, ", "))
		case err != nil || keep < 1 || keep > MaxKeep:
			return nil, fmt.Errorf("%s must keep between 1 and %d snapshots", kind, MaxKeep)
		case sch[kind] != 0:
			return nil, fmt.Errorf("%s is given twice", kind)
		}
		sch[kind] = keep
	}
	return sch, nil
}

func known(kind string) bool {
	for _, k := range Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// String is the canonical property value: kinds in Kinds order, or "off".
func (s Schedule) String() string {
	var parts []string
	for _, k := range Kinds {
		if s[k] > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", k, s[k]))
		}
	}
	if len(parts) == 0 {
		return "off"
	}
	return strings.Join(parts, ",")
}

// period names the hour, day, ISO week or month t falls in.
func period(kind string, t time.Time) string {
	switch kind {
	case "hourly":
		return t.Format("2006010215")
	case "daily":
		return t.Format("20060102")
	case "weekly":
		y, w := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", y, w)
	default:
		return t.Format("200601")
	}
}

// prefix is the start of the name of every automatic snapshot of kind.
func prefix(kind string) string { return "byonas-" + kind + "-" }

// Plan works out what a run at now does: snapshots to take (dataset@name)
// and snapshots to destroy. It changes nothing.
func Plan(now time.Time, datasets []zfs.Dataset, snaps []zfs.Snapshot) (take, destroy []string, err error) {
	byDataset := map[string][]zfs.Snapshot{}
	for _, s := range snaps {
		byDataset[s.Dataset] = append(byDataset[s.Dataset], s)
	}
	stamp := now.Format("20060102-1504")
	for _, d := range datasets {
		sch, perr := Parse(d.Schedule.Value)
		if perr != nil {
			// One bad value must not stop the others.
			err = fmt.Errorf("%s: %s: %w", d.Name, Property, perr)
			continue
		}
		for _, kind := range Kinds {
			keep := sch[kind]
			if keep == 0 {
				continue
			}
			var mine []zfs.Snapshot
			for _, s := range byDataset[d.Name] {
				if strings.HasPrefix(s.Snapshot, prefix(kind)) {
					mine = append(mine, s)
				}
			}
			// Oldest first; within one second, the name (which holds the time)
			// decides.
			sort.Slice(mine, func(i, j int) bool {
				if mine[i].Created != mine[j].Created {
					return mine[i].Created < mine[j].Created
				}
				return mine[i].Snapshot < mine[j].Snapshot
			})

			due := true
			for _, s := range mine {
				if period(kind, time.Unix(s.Created, 0).In(now.Location())) == period(kind, now) {
					due = false
				}
			}
			count := len(mine)
			if due {
				take = append(take, d.Name+"@"+prefix(kind)+stamp)
				count++
			}
			for i := 0; i < count-keep && i < len(mine); i++ {
				destroy = append(destroy, mine[i].Name)
			}
		}
	}
	return take, destroy, err
}

// kindOf is the kind of an automatic snapshot's full name.
func kindOf(name string) string {
	_, snap, _ := strings.Cut(name, "@")
	for _, k := range Kinds {
		if strings.HasPrefix(snap, prefix(k)) {
			return k
		}
	}
	return ""
}

// ZFS is what a run needs; replaceable for tests.
type ZFS interface {
	ListDatasets(ctx context.Context) ([]zfs.Dataset, error)
	ListSnapshots(ctx context.Context) ([]zfs.Snapshot, error)
	TakeSnapshots(ctx context.Context, names []string) error
	Destroy(ctx context.Context, name string, recursive bool) error
}

// Run takes the snapshots that are due and prunes the old ones. Snapshots
// are taken before anything is destroyed, so a run that fails halfway never
// leaves a dataset with fewer snapshots than it should have.
func Run(ctx context.Context, log *slog.Logger, z ZFS, now time.Time) error {
	datasets, err := z.ListDatasets(ctx)
	if err != nil {
		return err
	}
	snaps, err := z.ListSnapshots(ctx)
	if err != nil {
		return err
	}
	take, destroy, planErr := Plan(now, datasets, snaps)
	if planErr != nil {
		log.Error("skipping a dataset", "err", planErr)
	}

	// One zfs snapshot per pool and kind: all of a pool's hourlies are taken
	// at the same moment. (zfs takes at most one snapshot per dataset in a
	// command, so the kinds cannot share one.)
	groups := map[string][]string{}
	for _, name := range take {
		pool, _, _ := strings.Cut(name, "/")
		pool, _, _ = strings.Cut(pool, "@")
		groups[pool+" "+kindOf(name)] = append(groups[pool+" "+kindOf(name)], name)
	}
	var failed bool
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		pool, kind, _ := strings.Cut(key, " ")
		if err := z.TakeSnapshots(ctx, groups[key]); err != nil {
			log.Error("taking snapshots", "pool", pool, "kind", kind, "err", err)
			failed = true
			continue
		}
		log.Info("snapshots taken", "pool", pool, "kind", kind, "count", len(groups[key]))
	}
	if failed {
		// Without the new snapshots, pruning could leave too few.
		return fmt.Errorf("not all snapshots could be taken; nothing pruned")
	}
	for _, name := range destroy {
		if err := z.Destroy(ctx, name, false); err != nil {
			log.Error("pruning", "snapshot", name, "err", err)
			failed = true
			continue
		}
		log.Info("pruned", "snapshot", name)
	}
	if failed || planErr != nil {
		return fmt.Errorf("the run had errors; see above")
	}
	return nil
}

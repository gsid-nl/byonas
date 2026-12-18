package periodic

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const debianCron = `PATH=/usr/local/sbin:/usr/local/bin:/sbin:/bin:/usr/sbin:/usr/bin

# TRIM the first Sunday of every month.
24 0 1-7 * * root if [ $(date +\%w) -eq 0 ] && [ -x /usr/lib/zfs-linux/trim ]; then /usr/lib/zfs-linux/trim; fi

# Scrub the second Sunday of every month.
24 0 8-14 * * root if [ $(date +\%w) -eq 0 ] && [ -x /usr/lib/zfs-linux/scrub ]; then /usr/lib/zfs-linux/scrub; fi
`

// fake is a machine with the cron job, timers linked in a directory, and
// the two properties of pool tank; it records the commands run.
type fake struct {
	*System
	props map[string]string
	ran   []string
}

func newFake(t *testing.T, cron string, timers ...string) *fake {
	dir := t.TempDir()
	f := &fake{props: map[string]string{Scrub: "-", Trim: "-"}}
	f.System = &System{
		Cron:   filepath.Join(dir, "cron"),
		Timers: filepath.Join(dir, "wants"),
		// Wednesday 2026-12-16, noon.
		Now: func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) },
	}
	if cron != "" {
		os.WriteFile(f.Cron, []byte(cron), 0o644)
	}
	os.Mkdir(f.Timers, 0o755)
	for _, u := range timers {
		os.Symlink("/usr/lib/systemd/system/x", filepath.Join(f.Timers, u))
	}
	f.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := name + " " + strings.Join(args, " ")
		switch {
		case name == "zfs" && args[0] == "get":
			return []byte("org.debian:periodic-scrub\t" + f.props[Scrub] + "\norg.debian:periodic-trim\t" + f.props[Trim] + "\n"), nil
		case name == "zfs" && args[0] == "set":
			k, v, _ := strings.Cut(strings.TrimPrefix(args[1], "org.debian:periodic-"), "=")
			f.props[k] = v
		case name == "zfs" && args[0] == "inherit":
			f.props[strings.TrimPrefix(args[1], "org.debian:periodic-")] = "-"
		case name == "systemctl" && args[0] == "enable":
			os.Symlink("/usr/lib/systemd/system/x", filepath.Join(f.Timers, args[2]))
		case name == "systemctl" && args[0] == "disable":
			os.Remove(filepath.Join(f.Timers, args[2]))
		}
		f.ran = append(f.ran, cmd)
		return nil, nil
	}
	return f
}

func TestRead(t *testing.T) {
	jan10 := time.Date(2027, 1, 10, 0, 24, 0, 0, time.UTC).Unix()
	jan3 := time.Date(2027, 1, 3, 0, 24, 0, 0, time.UTC).Unix()
	monday := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC).Unix()
	jan1 := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	for _, c := range []struct {
		name         string
		cron         string
		timers       []string
		scrub, trim  string
		nvmeOnly     bool
		wantS, wantT Plan
	}{
		{name: "debian, disks", cron: debianCron, scrub: "-", trim: "-",
			wantS: Plan{Every: Monthly, When: "on the second Sunday of the month, at 00:24", Next: jan10},
			wantT: Plan{Every: Off, Note: "Debian trims only pools that are all NVMe disks by itself"}},
		{name: "debian, nvme", cron: debianCron, scrub: "auto", trim: "auto", nvmeOnly: true,
			wantS: Plan{Every: Monthly, When: "on the second Sunday of the month, at 00:24", Next: jan10},
			wantT: Plan{Every: Monthly, When: "on the first Sunday of the month, at 00:24", Next: jan3}},
		{name: "trim enabled on disks", cron: debianCron, scrub: "enable", trim: "enable",
			wantS: Plan{Every: Monthly, When: "on the second Sunday of the month, at 00:24", Next: jan10},
			wantT: Plan{Every: Monthly, When: "on the first Sunday of the month, at 00:24", Next: jan3}},
		{name: "disabled", cron: debianCron, scrub: "disable", trim: "disable", nvmeOnly: true,
			wantS: Plan{Every: Off}, wantT: Plan{Every: Off}},
		{name: "timers", cron: debianCron, scrub: "disable", trim: "disable",
			timers: []string{"zfs-scrub-weekly@tank.timer", "zfs-trim-monthly@tank.timer"},
			wantS:  Plan{Every: Weekly, When: "every Monday, between 00:00 and 01:00", By: "zfs-scrub-weekly@tank.timer", Next: monday},
			wantT:  Plan{Every: Monthly, When: "on the 1st of the month, between 00:00 and 01:00", By: "zfs-trim-monthly@tank.timer", Next: jan1}},
		{name: "another pool's timer", cron: debianCron, scrub: "disable", trim: "-", timers: []string{"zfs-scrub-weekly@backup.timer"},
			wantS: Plan{Every: Off}, wantT: Plan{Every: Off, Note: "Debian trims only pools that are all NVMe disks by itself"}},
		{name: "no cron job", scrub: "-", trim: "-",
			wantS: Plan{Every: Off, Note: "CRON has no scrub job"}, wantT: Plan{Every: Off, Note: "CRON has no trim job"}},
		{name: "commented out", cron: strings.ReplaceAll(debianCron, "24 0", "#24 0"), scrub: "-", trim: "-",
			wantS: Plan{Every: Off, Note: "CRON has no scrub job"}, wantT: Plan{Every: Off, Note: "CRON has no trim job"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, c.cron, c.timers...)
			f.props[Scrub], f.props[Trim] = c.scrub, c.trim
			got, err := f.Read(context.Background(), "tank", c.nvmeOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range []*Plan{&c.wantS, &c.wantT} {
				w.Note = strings.ReplaceAll(w.Note, "CRON", f.Cron)
				if w.Every == Monthly && w.By == "" {
					w.By = f.Cron
				}
			}
			if got.Pool != "tank" || got.Scrub != c.wantS || got.Trim != c.wantT {
				t.Errorf("got\n%+v\n%+v, want\n%+v\n%+v", got.Scrub, got.Trim, c.wantS, c.wantT)
			}
		})
	}
}

func TestNextSunday(t *testing.T) {
	j := &cronJob{minute: 24, week: 2}
	// On the second Sunday itself, before and after 00:24.
	before := time.Date(2026, 12, 13, 0, 10, 0, 0, time.UTC)
	if p := j.plan("c", before); p.Next != time.Date(2026, 12, 13, 0, 24, 0, 0, time.UTC).Unix() {
		t.Errorf("before: %v", time.Unix(p.Next, 0).UTC())
	}
	after := time.Date(2026, 12, 13, 0, 30, 0, 0, time.UTC)
	if p := j.plan("c", after); p.Next != time.Date(2027, 1, 10, 0, 24, 0, 0, time.UTC).Unix() {
		t.Errorf("after: %v", time.Unix(p.Next, 0).UTC())
	}
}

func TestSet(t *testing.T) {
	for _, c := range []struct {
		name               string
		cron               string
		timers             []string
		kind, every        string
		nvmeOnly           bool
		wantRan            []string
		wantEvery, wantVal string
	}{
		{name: "scrub weekly", cron: debianCron, kind: Scrub, every: Weekly,
			wantRan:   []string{"zfs set org.debian:periodic-scrub=disable tank", "systemctl enable --now zfs-scrub-weekly@tank.timer"},
			wantEvery: Weekly, wantVal: "disable"},
		{name: "scrub back to monthly", cron: debianCron, timers: []string{"zfs-scrub-weekly@tank.timer"}, kind: Scrub, every: Monthly,
			wantRan:   []string{"zfs inherit org.debian:periodic-scrub tank", "systemctl disable --now zfs-scrub-weekly@tank.timer"},
			wantEvery: Monthly, wantVal: "-"},
		{name: "scrub off", cron: debianCron, kind: Scrub, every: Off,
			wantRan:   []string{"zfs set org.debian:periodic-scrub=disable tank"},
			wantEvery: Off, wantVal: "disable"},
		{name: "scrub monthly without cron", kind: Scrub, every: Monthly,
			wantRan:   []string{"zfs set org.debian:periodic-scrub=disable tank", "systemctl enable --now zfs-scrub-monthly@tank.timer"},
			wantEvery: Monthly, wantVal: "disable"},
		{name: "trim monthly on SATA SSDs", cron: debianCron, kind: Trim, every: Monthly,
			wantRan:   []string{"zfs set org.debian:periodic-trim=enable tank"},
			wantEvery: Monthly, wantVal: "enable"},
		{name: "trim monthly on NVMe", cron: debianCron, kind: Trim, every: Monthly, nvmeOnly: true,
			wantRan:   []string{"zfs inherit org.debian:periodic-trim tank"},
			wantEvery: Monthly, wantVal: "-"},
		{name: "trim weekly to off", cron: debianCron, timers: []string{"zfs-trim-weekly@tank.timer"}, kind: Trim, every: Off,
			wantRan:   []string{"zfs set org.debian:periodic-trim=disable tank", "systemctl disable --now zfs-trim-weekly@tank.timer"},
			wantEvery: Off, wantVal: "disable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t, c.cron, c.timers...)
			if err := f.Set(context.Background(), "tank", c.kind, c.every, c.nvmeOnly); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(f.ran, c.wantRan) {
				t.Errorf("ran %q, want %q", f.ran, c.wantRan)
			}
			if f.props[c.kind] != c.wantVal {
				t.Errorf("property %q, want %q", f.props[c.kind], c.wantVal)
			}
			got, _ := f.Read(context.Background(), "tank", c.nvmeOnly)
			plan := got.Scrub
			if c.kind == Trim {
				plan = got.Trim
			}
			if plan.Every != c.wantEvery {
				t.Errorf("reads back %+v, want %s", plan, c.wantEvery)
			}
		})
	}
}

func TestSetRefuses(t *testing.T) {
	f := newFake(t, debianCron)
	for _, c := range [][3]string{{"tank", "resilver", Weekly}, {"tank", Scrub, "daily"}, {"my pool", Scrub, Weekly}, {"a/b", Scrub, Weekly}} {
		if err := f.Set(context.Background(), c[0], c[1], c[2], false); err == nil {
			t.Errorf("%q accepted", c)
		}
	}
	if len(f.ran) != 0 {
		t.Errorf("ran %q", f.ran)
	}
}

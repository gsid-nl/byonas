// Package periodic reads and sets how often a pool is scrubbed and trimmed.
//
// Debian's zfsutils-linux does both by itself: a cron job scrubs every
// pool on the second Sunday of the month and trims the pools of NVMe disks
// on the first, and a user property on the pool's root dataset
// (org.debian:periodic-scrub, org.debian:periodic-trim: auto, enable or
// disable) lets a pool out or in. It also ships the timers
// zfs-scrub-weekly@POOL.timer and zfs-scrub-monthly@POOL.timer, and the
// same for trim. byonas keeps to those: monthly is Debian's cron job
// (a monthly timer only where the cron job is gone), weekly a weekly timer
// with the cron job told to skip the pool, off the cron job told to skip
// it and no timer. What the machine does is read back from the same three
// places, so a change made by hand shows too.
package periodic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The kinds of periodic work, and how often.
const (
	Scrub   = "scrub"
	Trim    = "trim"
	Off     = "off"
	Weekly  = "weekly"
	Monthly = "monthly"
)

// Plan is how often one kind of work runs on a pool.
type Plan struct {
	Every string `json:"every"` // off, weekly, monthly
	// When says when, as a sentence part: "on the second Sunday of the
	// month, at 00:24".
	When string `json:"when,omitempty"`
	// By is what starts it: the cron job's file or the timer's unit.
	By string `json:"by,omitempty"`
	// Next is the next run, unix seconds; 0 when off or not known.
	Next int64 `json:"next,omitempty"`
	// Note explains an off that nobody chose.
	Note string `json:"note,omitempty"`
}

// Pool is the schedule of one pool.
type Pool struct {
	Pool  string `json:"pool"`
	Scrub Plan   `json:"scrub"`
	Trim  Plan   `json:"trim"`
	// SSD: the pool has a disk that is not a spinning one, so TRIM matters.
	SSD bool `json:"ssd"`
}

// System is where the schedule lives; the fields are replaceable for tests.
type System struct {
	Cron   string // /etc/cron.d/zfsutils-linux
	Timers string // where systemctl enable links timers
	Run    func(ctx context.Context, name string, args ...string) ([]byte, error)
	Now    func() time.Time
}

// New returns the System of this machine.
func New() *System {
	return &System{
		Cron:   "/etc/cron.d/zfsutils-linux",
		Timers: "/etc/systemd/system/timers.target.wants",
		Run:    run,
		Now:    time.Now,
	}
}

// unitSafe: a pool name systemd takes as a unit's instance as it is.
var unitSafe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,200}$`)

func property(kind string) string { return "org.debian:periodic-" + kind }

func timer(kind, every, pool string) string {
	return "zfs-" + kind + "-" + every + "@" + pool + ".timer"
}

// cronJob is Debian's cron line for a kind of work.
type cronJob struct {
	minute, hour int
	week         int // which Sunday of the month, 1 to 4; 0 when not that shape
}

// cron reads Debian's cron job for kind: nil when it is gone or commented out.
func (s *System) cron(kind string) *cronJob {
	b, err := os.ReadFile(s.Cron)
	if err != nil {
		return nil
	}
	for _, l := range strings.Split(string(b), "\n") {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") || !strings.Contains(t, "/usr/lib/zfs-linux/"+kind) {
			continue
		}
		j := &cronJob{}
		f := strings.Fields(t)
		if len(f) < 3 {
			return j
		}
		j.minute, _ = strconv.Atoi(f[0])
		j.hour, _ = strconv.Atoi(f[1])
		if lo, hi, ok := strings.Cut(f[2], "-"); ok && strings.Contains(t, "-eq 0") {
			l, _ := strconv.Atoi(lo)
			h, _ := strconv.Atoi(hi)
			if h-l == 6 && l%7 == 1 && l <= 22 {
				j.week = l/7 + 1
			}
		}
		return j
	}
	return nil
}

var ordinal = []string{"", "first", "second", "third", "fourth"}

func (j *cronJob) plan(file string, now time.Time) Plan {
	p := Plan{Every: Monthly, By: file, When: "as " + file + " says"}
	if j.week == 0 {
		return p
	}
	p.When = fmt.Sprintf("on the %s Sunday of the month, at %02d:%02d", ordinal[j.week], j.hour, j.minute)
	d := time.Date(now.Year(), now.Month(), now.Day(), j.hour, j.minute, 0, 0, now.Location())
	for i := 0; i < 70; i++ {
		if c := d.AddDate(0, 0, i); c.After(now) && c.Weekday() == time.Sunday && (c.Day()-1)/7+1 == j.week {
			p.Next = c.Unix()
			break
		}
	}
	return p
}

// timerPlan is what the zfsutils timers do: OnCalendar weekly (Monday
// 00:00) or monthly (the 1st, 00:00), up to an hour later at random.
func timerPlan(every, unit string, now time.Time) Plan {
	p := Plan{Every: every, By: unit}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	if every == Weekly {
		p.When = "every Monday, between 00:00 and 01:00"
		days := (8 - int(now.Weekday())) % 7
		if days == 0 {
			days = 7
		}
		p.Next = midnight.AddDate(0, 0, days).Unix()
	} else {
		p.When = "on the 1st of the month, between 00:00 and 01:00"
		p.Next = time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, now.Location()).Unix()
	}
	return p
}

func (s *System) enabled(unit string) bool {
	_, err := os.Lstat(filepath.Join(s.Timers, unit))
	return err == nil
}

// props reads both Debian properties of pool: "-" for one not set.
func (s *System) props(ctx context.Context, pool string) (map[string]string, error) {
	out, err := s.Run(ctx, "zfs", "get", "-H", "-o", "property,value", property(Scrub)+","+property(Trim), pool)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if k, v, ok := strings.Cut(l, "\t"); ok {
			m[strings.TrimPrefix(k, "org.debian:periodic-")] = v
		}
	}
	return m, nil
}

// Read says how often pool is scrubbed and trimmed. nvmeOnly: every disk of
// the pool is an NVMe one, which Debian's cron job trims unasked.
func (s *System) Read(ctx context.Context, pool string, nvmeOnly bool) (Pool, error) {
	props, err := s.props(ctx, pool)
	if err != nil {
		return Pool{}, err
	}
	now := s.Now()
	p := Pool{Pool: pool}
	for _, kind := range []string{Scrub, Trim} {
		v := props[kind]
		var plan Plan
		switch {
		case s.enabled(timer(kind, Weekly, pool)):
			plan = timerPlan(Weekly, timer(kind, Weekly, pool), now)
		case s.enabled(timer(kind, Monthly, pool)):
			plan = timerPlan(Monthly, timer(kind, Monthly, pool), now)
		default:
			job := s.cron(kind)
			auto := v == "" || v == "-" || v == "auto"
			runs := v == "enable" || (auto && (kind == Scrub || nvmeOnly))
			switch {
			case job != nil && runs:
				plan = job.plan(s.Cron, now)
			case job == nil:
				plan = Plan{Every: Off, Note: s.Cron + " has no " + kind + " job"}
			case v == "disable":
				plan = Plan{Every: Off}
			default:
				plan = Plan{Every: Off, Note: "Debian trims only pools that are all NVMe disks by itself"}
			}
		}
		if kind == Scrub {
			p.Scrub = plan
		} else {
			p.Trim = plan
		}
	}
	return p, nil
}

// Set makes kind run every off, weekly or monthly on pool.
func (s *System) Set(ctx context.Context, pool, kind, every string, nvmeOnly bool) error {
	if kind != Scrub && kind != Trim {
		return fmt.Errorf("%q is neither scrub nor trim", kind)
	}
	if every != Off && every != Weekly && every != Monthly {
		return fmt.Errorf("%q is not off, weekly or monthly", every)
	}
	if !unitSafe.MatchString(pool) {
		return fmt.Errorf("pool %q cannot have a timer of its own", pool)
	}
	// What the cron job is to do with the pool, and which timer runs.
	cronValue, unit := "disable", ""
	switch {
	case every == Weekly:
		unit = timer(kind, Weekly, pool)
	case every == Monthly && s.cron(kind) == nil:
		unit = timer(kind, Monthly, pool)
	case every == Monthly && kind == Scrub:
		cronValue = "" // auto, Debian's own
	case every == Monthly && nvmeOnly:
		cronValue = ""
	case every == Monthly:
		cronValue = "enable"
	}
	// The cron job first, so that for a moment the pool is rather scrubbed
	// twice than not at all.
	var err error
	if cronValue == "" {
		_, err = s.Run(ctx, "zfs", "inherit", property(kind), pool)
	} else {
		_, err = s.Run(ctx, "zfs", "set", property(kind)+"="+cronValue, pool)
	}
	if err != nil {
		return err
	}
	if unit != "" {
		if _, err := s.Run(ctx, "systemctl", "enable", "--now", unit); err != nil {
			return err
		}
	}
	for _, e := range []string{Weekly, Monthly} {
		if u := timer(kind, e, pool); u != unit && s.enabled(u) {
			if _, err := s.Run(ctx, "systemctl", "disable", "--now", u); err != nil {
				return err
			}
		}
	}
	return nil
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && stderr.Len() > 0 {
			return nil, fmt.Errorf("%s: %s", name, strings.TrimSpace(stderr.String()))
		}
		return nil, fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return out, nil
}

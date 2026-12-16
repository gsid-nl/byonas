package agent

import (
	"fmt"
	"net/url"
	"time"
)

// What byonas-agent status and the tray icon say about a Status.

// Level is how a status, or one line of it, goes: the worst line sets the
// colour of the tray icon.
type Level int

const (
	LevelOK Level = iota
	// LevelBusy: a backup, restore or sync round runs.
	LevelBusy
	// LevelAway: byonas cannot be reached, as on a laptop away from home.
	LevelAway
	// LevelWarn: something waits for the person.
	LevelWarn
	LevelError
)

// Line is one thing the status says; Folder, when set, is the folder on
// the machine it is about.
type Line struct {
	Text   string
	Level  Level
	Folder string
}

// StaleBackup is when a backup is overdue enough to warn about: three
// times the interval, and at least a day.
func StaleBackup(everyHours int) time.Duration {
	return max(3*time.Duration(max(everyHours, 1))*time.Hour, 24*time.Hour)
}

// Lines is what s says, line by line, at now.
func (s *Status) Lines(now time.Time) []Line {
	var out []Line
	add := func(l Level, f string, a ...any) { out = append(out, Line{Text: fmt.Sprintf(f, a...), Level: l}) }
	if s.Stale {
		add(LevelError, "The agent does not run: it was last heard of %s", When(s.Written, now))
	}
	switch {
	case s.Unknown:
		add(LevelError, "byonas does not know this machine any more: pair it again from the Backups page")
	case s.Unreachable != nil:
		add(LevelAway, "Cannot reach byonas since %s: %s", When(*s.Unreachable, now), s.Error)
	}

	switch l := s.Last; {
	case s.Running != nil:
		t := fmt.Sprintf("Backing up since %s", When(*s.Running, now))
		if p := s.Progress; p != nil && p.TotalBytes > 0 {
			t += fmt.Sprintf(": %.0f%%, %s of %s", p.Percent, Size(p.BytesDone), Size(p.TotalBytes))
		}
		add(LevelBusy, "%s", t)
	case l == nil:
		add(LevelOK, "No backup yet")
	case l.Stopped && l.Error == LeftHome:
		add(LevelOK, "The last backup stopped at %s, when this machine left home", When(l.End, now))
	case l.Stopped:
		add(LevelOK, "The last backup was stopped from byonas (%s)", When(l.End, now))
	case !l.OK:
		add(LevelError, "The last backup (%s) failed: %s", When(l.End, now), l.Error)
	default:
		t := fmt.Sprintf("Last backup %s: %s", When(l.End, now), files(l.FilesNew+l.FilesChanged))
		if l.Error != "" {
			t += " (" + l.Error + ")"
		}
		add(LevelOK, "%s", t)
	}
	if s.Running == nil && s.LastGood != nil && now.Sub(*s.LastGood) > StaleBackup(s.EveryHours) {
		add(LevelWarn, "No good backup since %s", When(*s.LastGood, now))
	}
	if len(s.Paths) > 0 {
		add(LevelOK, "Backs up every %s:", hours(s.EveryHours))
		for _, p := range s.Paths {
			out = append(out, Line{Text: "    " + p, Folder: p})
		}
	}

	if r := s.Restore; r != nil {
		switch {
		case r.End == nil:
			t := "Restoring to " + r.Target
			if r.Progress != nil && r.Progress.TotalBytes > 0 {
				t += fmt.Sprintf(": %.0f%%", r.Progress.Percent)
			}
			add(LevelBusy, "%s", t)
		case now.Sub(*r.End) > time.Hour:
		case r.OK:
			add(LevelOK, "Restored to %s (%s)", r.Target, When(*r.End, now))
		default:
			add(LevelError, "The restore to %s failed: %s", r.Target, r.Error)
		}
	}

	if v := s.VPN; v != nil && !s.Stale && !s.Unknown {
		switch {
		case v.Error != "":
			add(LevelWarn, "VPN: %s", v.Error)
		case v.On != nil:
			add(LevelOK, "VPN: on since %s, you reach home from here", When(*v.On, now))
		case v.Off:
			add(LevelOK, "VPN: switched off")
		case v.Home:
			add(LevelOK, "VPN: not needed, this machine is at home")
		default:
			add(LevelOK, "VPN: off, the NAS cannot be reached from here")
		}
	}

	for _, f := range s.Syncs {
		l := Line{Folder: f.Local, Level: LevelOK}
		switch {
		case f.Deletes > 0:
			l.Level, l.Text = LevelWarn, fmt.Sprintf("%s: %d deletes wait until you allow them on the Backups page", f.Local, f.Deletes)
		case f.Error != "":
			l.Level, l.Text = LevelError, fmt.Sprintf("%s: the sync fails: %s", f.Local, f.Error)
		case f.Running != nil:
			l.Level, l.Text = LevelBusy, f.Local+": syncing"
		case f.Last == nil:
			l.Text = f.Local + ": the first sync is to come"
		default:
			l.Text = fmt.Sprintf("%s: in sync (last round %s)", f.Local, When(*f.Last, now))
		}
		if f.Troubles > 0 && f.Deletes == 0 && f.Error == "" {
			l.Level = max(l.Level, LevelWarn)
			l.Text += fmt.Sprintf(" (%s)", plural(f.Troubles, "file", "files")+" could not be synced, see the Backups page")
		}
		out = append(out, l)
	}
	return out
}

// About is what the machine knows of its own agent: the next backup, the NAS
// it talks to, its version and since when it runs.
func (s *Status) About(now time.Time) []Line {
	var out []Line
	add := func(f string, a ...any) { out = append(out, Line{Text: fmt.Sprintf(f, a...)}) }
	switch {
	case s.Next == nil || s.Stale || s.Unknown:
	case s.VPN != nil && s.VPN.Waits:
		add("Next backup: when this machine is home")
	case s.Next.After(now):
		add("Next backup: %s", When(*s.Next, now))
	case s.Unreachable != nil:
		add("Next backup: as soon as byonas can be reached")
	}
	nas := s.URL
	if u, err := url.Parse(s.URL); err == nil && u.Host != "" {
		nas = u.Host
	}
	switch {
	case s.Reached == nil:
		add("NAS: %s, no contact yet", nas)
	case s.Unreachable != nil || s.Stale:
		add("NAS: %s, last contact %s", nas, When(*s.Reached, now))
	default:
		add("NAS: %s, connected", nas)
	}
	if s.Stale || s.Started.IsZero() {
		add("Agent version %s", s.Version)
	} else {
		add("Agent version %s, runs since %s", s.Version, When(s.Started, now))
	}
	return out
}

// Headline is the status in a few words, with the worst level of its
// lines: for the tray icon's tooltip and the first line of status.
func (s *Status) Headline(now time.Time) (Level, string) {
	lines := s.Lines(now)
	worst := LevelOK
	for _, l := range lines {
		worst = max(worst, l.Level)
	}
	if worst == LevelOK {
		if s.Last != nil && s.Last.OK {
			return LevelOK, "All is well: last backup " + When(s.Last.End, now)
		}
		return LevelOK, "All is well"
	}
	for _, l := range lines {
		if l.Level == worst {
			return worst, l.Text
		}
	}
	return worst, ""
}

// When is t for a person: the time today, else the day too.
func When(t time.Time, now time.Time) string {
	t, now = t.Local(), now.Local()
	switch y, m, d := t.Date(); {
	case y == now.Year() && m == now.Month() && d == now.Day():
		return t.Format("15:04")
	case y == now.Year():
		return t.Format("Mon 2 Jan 15:04")
	default:
		return t.Format("2 Jan 2006 15:04")
	}
}

// Size is n bytes for a person.
func Size(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func files(n int) string { return plural(n, "file", "files") + " new or changed" }

func plural(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

func hours(n int) string {
	if n <= 1 {
		return "hour"
	}
	return fmt.Sprintf("%d hours", n)
}

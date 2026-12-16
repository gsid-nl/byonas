package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// Status leaves out what other users on the machine must not read: the
// files being backed up and the files a sync had trouble with.
func TestStatusLeavesOutFileNames(t *testing.T) {
	a := &Agent{cfg: &Config{Name: "pc"}, now: time.Now,
		progress: &agentproto.Progress{Percent: 10, CurrentFiles: []string{"/home/anna/diary.txt"}},
		syncs: map[string]*syncRunner{"s1": {local: "/home/anna/Docs",
			state: agentproto.SyncState{ID: "s1", Problems: []string{"/home/anna/Docs/secret.pdf: denied"}}}}}
	s := a.Status()
	if s.Progress == nil || s.Progress.CurrentFiles != nil || a.progress.CurrentFiles == nil {
		t.Errorf("progress %+v", s.Progress)
	}
	if len(s.Syncs) != 1 || s.Syncs[0].Problems != nil || s.Syncs[0].Troubles != 1 || s.Syncs[0].Local != "/home/anna/Docs" {
		t.Errorf("syncs %+v", s.Syncs)
	}
}

func TestWriteReadStatus(t *testing.T) {
	d := Dirs{Status: t.TempDir() + "/status"}
	if _, err := ReadStatus(d); err != ErrNoStatus {
		t.Fatalf("no file: %v", err)
	}
	for _, c := range []struct {
		ago   time.Duration
		stale bool
	}{{time.Second, false}, {StaleAfter + time.Second, true}} {
		if err := writeStatus(d.Status, Status{Name: "pc", Written: time.Now().Add(-c.ago)}); err != nil {
			t.Fatal(err)
		}
		s, err := ReadStatus(d)
		if err != nil || s.Name != "pc" || s.Stale != c.stale {
			t.Errorf("%v ago: %+v, %v", c.ago, s, err)
		}
	}
}

func TestHeadline(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.Local)
	ago := func(d time.Duration) *time.Time { t := now.Add(-d); return &t }
	good := &agentproto.Run{OK: true, End: now.Add(-time.Hour), FilesNew: 1}
	for _, c := range []struct {
		name  string
		s     Status
		level Level
		text  string
	}{
		{"well", Status{Last: good, LastGood: ago(time.Hour), EveryHours: 6}, LevelOK, "All is well: last backup 11:00"},
		{"running", Status{Last: good, Running: ago(time.Minute), Progress: &agentproto.Progress{Percent: 45, BytesDone: 45 << 20, TotalBytes: 100 << 20}},
			LevelBusy, "Backing up since 11:59: 45%, 45.0 MB of 100.0 MB"},
		{"away", Status{Last: good, Unreachable: ago(time.Hour), Error: "no route"}, LevelAway, "Cannot reach byonas since 11:00: no route"},
		{"failed", Status{Last: &agentproto.Run{End: now.Add(-time.Hour), Error: "repository is locked"}}, LevelError, "The last backup (11:00) failed: repository is locked"},
		{"overdue", Status{Last: good, LastGood: ago(4 * 24 * time.Hour), EveryHours: 24}, LevelWarn, "No good backup since Fri 11 Dec 12:00"},
		{"deletes", Status{Last: good, Syncs: []SyncStatus{{SyncState: agentproto.SyncState{Deletes: 12}, Local: "/home/a/Docs"}}},
			LevelWarn, "/home/a/Docs: 12 deletes wait until you allow them on the Backups page"},
		{"stale", Status{Last: good, Stale: true, Written: now.Add(-time.Hour)}, LevelError, "The agent does not run: it was last heard of 11:00"},
	} {
		level, text := c.s.Headline(now)
		if level != c.level || text != c.text {
			t.Errorf("%s: %v %q", c.name, level, text)
		}
	}
	got := (&Status{Paths: []string{"/home", "/srv"}, EveryHours: 6}).Lines(now)
	if n := len(got); n < 3 || got[n-3].Text != "Backs up every 6 hours:" || got[n-2].Folder != "/home" || strings.TrimSpace(got[n-1].Text) != "/srv" {
		t.Errorf("lines %+v", got)
	}
}

func TestAbout(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.Local)
	at := func(d time.Duration) *time.Time { t := now.Add(d); return &t }
	base := Status{Version: "1.2.3", URL: "https://nas.home", Started: now.Add(-3 * time.Hour), Reached: at(-time.Hour)}
	for _, c := range []struct {
		name string
		set  func(*Status)
		want []string
	}{
		{"well", func(s *Status) { s.Next = at(2 * time.Hour) }, []string{"Next backup: 14:00", "NAS: nas.home, connected", "Agent version 1.2.3, runs since 09:00"}},
		{"away", func(s *Status) { s.Next, s.Unreachable = at(-time.Minute), at(-time.Hour) },
			[]string{"Next backup: as soon as byonas can be reached", "NAS: nas.home, last contact 11:00", "Agent version 1.2.3, runs since 09:00"}},
		{"new", func(s *Status) { s.Reached = nil }, []string{"NAS: nas.home, no contact yet", "Agent version 1.2.3, runs since 09:00"}},
		{"stale", func(s *Status) { s.Next, s.Stale = at(time.Hour), true }, []string{"NAS: nas.home, last contact 11:00", "Agent version 1.2.3"}},
	} {
		s := base
		c.set(&s)
		var got []string
		for _, l := range s.About(now) {
			got = append(got, l.Text)
		}
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %q", c.name, got)
		}
	}
}

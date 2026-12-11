package schedule

import (
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/zfs"
)

func TestParseStatus(t *testing.T) {
	cases := map[string]Status{
		"ActiveState=active\nResult=success\n\nActiveState=inactive\nResult=success\n":   {TimerActive: true},
		"ActiveState=inactive\nResult=success\n\nActiveState=failed\nResult=exit-code\n": {LastFailed: true},
		"": {},
	}
	for out, want := range cases {
		if got := parseStatus([]byte(out)); got != want {
			t.Errorf("parseStatus(%q) = %+v, want %+v", out, got, want)
		}
	}
}

func TestCheck(t *testing.T) {
	running := &Status{TimerActive: true}
	fresh := snap("tank/a", "byonas-hourly-x", now.Add(-30*time.Minute))
	stale := snap("tank/a", "byonas-hourly-y", now.Add(-5*time.Hour))
	bad := ds("tank/b", "hourly=many")
	bad.Schedule.Source = "local"

	cases := []struct {
		name      string
		datasets  []zfs.Dataset
		snaps     []zfs.Snapshot
		status    *Status
		attention string // "" for none; else a part of the only message
		note      string
	}{
		{"none scheduled", []zfs.Dataset{ds("tank", "-")}, nil, running, "", "No dataset has automatic snapshots"},
		{"fresh", []zfs.Dataset{ds("tank/a", "hourly=24")}, []zfs.Snapshot{fresh}, running, "", ""},
		{"not taken yet", []zfs.Dataset{ds("tank/a", "hourly=24")}, nil, running, "", ""},
		{"stale", []zfs.Dataset{ds("tank/a", "hourly=24")}, []zfs.Snapshot{stale}, running, "tank/a (newest hourly snapshot 5 hours old)", ""},
		{"stale but older one fresh", []zfs.Dataset{ds("tank/a", "hourly=24")}, []zfs.Snapshot{fresh, stale}, running, "", ""},
		{"timer stopped", []zfs.Dataset{ds("tank/a", "daily=7")}, nil, &Status{}, "timer is not running", ""},
		{"last run failed", []zfs.Dataset{ds("tank/a", "daily=7")}, nil, &Status{TimerActive: true, LastFailed: true}, "last automatic snapshot run failed", ""},
		{"status unknown", []zfs.Dataset{ds("tank/a", "daily=7")}, nil, nil, "", ""},
		{"unreadable schedule", []zfs.Dataset{bad, ds("tank/b/c", "hourly=many")}, nil, running, "tank/b has a snapshot schedule byonas cannot read", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attention, notes := Check(now, c.datasets, c.snaps, c.status)
			if c.attention == "" && len(attention) > 0 || c.attention != "" && (len(attention) != 1 || !strings.Contains(attention[0], c.attention)) {
				t.Errorf("attention %q, want %q", attention, c.attention)
			}
			if c.note == "" && len(notes) > 0 || c.note != "" && (len(notes) != 1 || !strings.Contains(notes[0], c.note)) {
				t.Errorf("notes %q, want %q", notes, c.note)
			}
		})
	}
}

func TestScheduled(t *testing.T) {
	got := Scheduled([]zfs.Dataset{ds("tank", "-"), ds("tank/a", "hourly=24"), ds("tank/b", "off"), ds("tank/c", "weird")})
	if len(got) != 1 || got[0] != "tank/a" {
		t.Errorf("%v", got)
	}
}

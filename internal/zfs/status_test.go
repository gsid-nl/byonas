package zfs

import (
	"os"
	"strings"
	"testing"
)

// testdata/status-*.json are real `zpool status -j --json-int` output from
// the development VM (OpenZFS 2.3.9): a healthy raidz1 pool after a scrub,
// and the same pool with one disk taken offline.

func readStatus(t *testing.T, file string) Status {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	st, err := parseStatus(b)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := st["devpool"]
	if !ok {
		t.Fatalf("no devpool in %v", st)
	}
	return s
}

func TestParseStatusHealthy(t *testing.T) {
	s := readStatus(t, "status-devpool.json")
	if len(s.Vdevs) != 1 || s.Vdevs[0].Type != "raidz" || len(s.Vdevs[0].Children) != 4 {
		t.Fatalf("layout: %+v", s.Vdevs)
	}
	for i, d := range s.Vdevs[0].Children {
		if want := "/var/lib/devpool/disk" + string(rune('1'+i)); d.Name != want || d.State != "ONLINE" {
			t.Fatalf("disk %d: %+v, want %s ONLINE (in zpool's order)", i, d, want)
		}
	}
	if s.Scan == nil || s.Scan.Function != "SCRUB" || s.Scan.State != "FINISHED" || s.Scan.End == 0 {
		t.Fatalf("scan: %+v", s.Scan)
	}
	if s.Errors != 0 || s.Message != "" {
		t.Fatalf("errors %d, message %q", s.Errors, s.Message)
	}
}

func TestParseStatusDegraded(t *testing.T) {
	s := readStatus(t, "status-degraded.json")
	if s.Vdevs[0].State != "DEGRADED" || s.Vdevs[0].Children[1].State != "OFFLINE" {
		t.Fatalf("states: %+v", s.Vdevs[0])
	}
	if !strings.HasPrefix(s.Message, "One or more devices has been taken offline") || strings.ContainsAny(s.Message, "\n\t") {
		t.Fatalf("message: %q", s.Message)
	}
	if !strings.HasPrefix(s.Action, "Online the device") {
		t.Fatalf("action: %q", s.Action)
	}
}

func TestParseStatusGarbage(t *testing.T) {
	if _, err := parseStatus([]byte("pool: devpool\n state: ONLINE\n")); err == nil {
		t.Fatal("text output accepted")
	}
}

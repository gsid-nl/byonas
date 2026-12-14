package cloudsync

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestReadAccounts(t *testing.T) {
	conf := "[google_drive]\ntype = drive\nclient_id = 123.apps\nclient_secret = x\ntoken = {\"access_token\":\"a\"}\n\n# comment\n[box]\ntype=dropbox\n"
	got := readAccounts(conf)
	want := []account{{name: "google_drive", kind: "drive", ownApp: true}, {name: "box", kind: "dropbox"}}
	if !slices.Equal(got, want) {
		t.Fatalf("readAccounts = %+v, want %+v", got, want)
	}
}

func TestTaskCheck(t *testing.T) {
	accounts := []account{{name: "gd", kind: "drive"}}
	others := []Task{{Name: "photos", Local: "/mnt/storage/photos"}}
	good := Task{Name: "docs", Local: "/mnt/storage/docs/", Account: "gd", Path: "/Work/", Direction: Up, EveryMinutes: 15}
	if err := good.check(accounts, others); err != nil {
		t.Fatalf("good task refused: %v", err)
	}
	if good.Local != "/mnt/storage/docs" || good.Path != "Work" {
		t.Errorf("not cleaned: %q %q", good.Local, good.Path)
	}
	bad := map[string]func(*Task){
		"name":      func(x *Task) { x.Name = "Docs" },
		"account":   func(x *Task) { x.Account = "nope" },
		"relative":  func(x *Task) { x.Local = "mnt/docs" },
		"root":      func(x *Task) { x.Local = "/" },
		"etc":       func(x *Task) { x.Local = "/etc/ssh" },
		"var/lib":   func(x *Task) { x.Local = "/var/lib/docker" },
		"newline":   func(x *Task) { x.Path = "a\nb" },
		"direction": func(x *Task) { x.Direction = "sideways" },
		"every":     func(x *Task) { x.EveryMinutes = 7 },
		"limit":     func(x *Task) { x.LimitKiB = -1 },
		"inside":    func(x *Task) { x.Local = "/mnt/storage/photos/2024" },
		"around":    func(x *Task) { x.Local = "/mnt/storage" },
	}
	for name, change := range bad {
		x := Task{Name: "docs", Local: "/mnt/storage/docs", Account: "gd", Direction: Up, EveryMinutes: 15}
		change(&x)
		if err := x.check(accounts, others); err == nil {
			t.Errorf("%s: accepted %+v", name, x)
		}
	}
	// Changing a task does not clash with itself.
	same := Task{Name: "photos", Local: "/mnt/storage/photos", Account: "gd", Direction: Down, EveryMinutes: 60}
	if err := same.check(accounts, others); err != nil {
		t.Errorf("changing a task: %v", err)
	}
}

func TestUnitFiles(t *testing.T) {
	task := Task{Name: "docs", Local: `/mnt/storage/My "Docs" 100%`, Account: "gd", Path: "Work $HOME", Direction: Both, EveryMinutes: 60, LimitKiB: 500}
	service, timer := task.unitFiles("drive")
	if !strings.HasPrefix(service, marker) || !strings.HasPrefix(timer, marker) {
		t.Error("marker missing")
	}
	cmds := execLines(service)
	if len(cmds) != 2 {
		t.Fatalf("both ways is two runs, got %d:\n%s", len(cmds), service)
	}
	down, up := cmds[0], cmds[1]
	if down[0] != Rclone || down[1] != "copy" || up[1] != "copy" {
		t.Errorf("verbs: %v / %v", down[:2], up[:2])
	}
	// What systemd hands rclone, after its own unescaping of % and $.
	unescape := func(s string) string { return strings.NewReplacer("%%", "%", "$$", "$").Replace(s) }
	if got := unescape(down[len(down)-2]); got != "gd:Work $HOME" {
		t.Errorf("source down = %q", got)
	}
	if got := unescape(down[len(down)-1]); got != `/mnt/storage/My "Docs" 100%` {
		t.Errorf("target down = %q", got)
	}
	if slices.Contains(down, "--drive-skip-gdocs") || slices.Contains(up, "--drive-skip-gdocs") || !slices.Contains(down, "500K") {
		t.Errorf("flags: %v", down)
	}
	if !strings.Contains(timer, "OnCalendar=hourly\n") || !strings.Contains(timer, "every 1 h") {
		t.Errorf("timer:\n%s", timer)
	}
	if !strings.Contains(service, `RequiresMountsFor="/mnt/storage/My \"Docs\" 100%%"`) {
		t.Errorf("RequiresMountsFor:\n%s", service)
	}

	// Down from Drive exports Google Docs; up sync mirrors.
	task.Direction = Down
	service, _ = task.unitFiles("drive")
	if cmds := execLines(service); len(cmds) != 1 || cmds[0][1] != "sync" || slices.Contains(cmds[0], "--drive-skip-gdocs") {
		t.Errorf("down: %v", cmds)
	}
	task.Direction = Up
	service, _ = task.unitFiles("drive")
	if cmds := execLines(service); len(cmds) != 1 || unescape(cmds[0][len(cmds[0])-1]) != "gd:Work $HOME" || !slices.Contains(cmds[0], "--drive-skip-gdocs") {
		t.Errorf("up to Drive: %v", cmds)
	}
	service, _ = task.unitFiles("dropbox")
	if cmds := execLines(service); slices.Contains(cmds[0], "--drive-skip-gdocs") {
		t.Errorf("up to Dropbox: %v", cmds)
	}
}

func TestManualUnit(t *testing.T) {
	unit := `[Service]
Type=oneshot
ExecStart=/usr/bin/rclone copy --config /etc/rclone/rclone.conf --transfers 4 google_drive:/ /mnt/storage/GoogleDrive
ExecStart=/usr/bin/rclone copy --drive-client-secret=abc /mnt/storage/GoogleDrive google_drive:/
`
	cmds := execLines(unit)
	if !runsRclone(cmds) || len(cmds) != 2 || cmds[0][len(cmds[0])-2] != "google_drive:/" {
		t.Fatalf("execLines = %q", cmds)
	}
	if r := redact(cmds[1]); r[2] != "--drive-client-secret=…" {
		t.Errorf("redact = %q", r)
	}
	if r := redact([]string{"rclone", "--password", "pw", "x"}); r[2] != "…" || r[3] != "x" {
		t.Errorf("redact = %q", r)
	}
	if runsRclone(execLines("ExecStart=/usr/bin/restic backup /home\n")) {
		t.Error("restic taken for rclone")
	}
	if got := usedBy("google_drive", nil, []manualUnit{{unit: "nas-gdrive-sync.service", commands: cmds}}); !slices.Equal(got, []string{"nas-gdrive-sync.service"}) {
		t.Errorf("usedBy = %v", got)
	}
}

func TestToken(t *testing.T) {
	paste := "Paste the following into your remote machine --->\n{\"access_token\":\"ya29\",\"token_type\":\"Bearer\",\"refresh_token\":\"1//x\",\"expiry\":\"2026-12-13T15:00:00Z\"}\n<---End paste"
	tok, err := token(paste)
	if err != nil || !strings.HasPrefix(tok, "{") || !strings.Contains(tok, `"refresh_token":"1//x"`) {
		t.Fatalf("token = %q, %v", tok, err)
	}
	for _, bad := range []string{"", "hello", "{not json}", `{"foo":"bar"}`} {
		if _, err := token(bad); err == nil {
			t.Errorf("token(%q) accepted", bad)
		}
	}
}

func TestParseRun(t *testing.T) {
	lines := []string{
		`{"level":"notice","msg":"stats","stats":{"bytes":100,"elapsedTime":10,"totalBytes":1000,"transfers":1,"totalTransfers":5,"transferring":[{"name":"a.jpg"}]}}`,
		`{"level":"error","msg":"Failed to copy: permission denied","object":"b.jpg"}`,
		`{"level":"notice","msg":"stats","stats":{"bytes":1000,"elapsedTime":20,"totalBytes":1000,"transfers":5,"totalTransfers":5,"errors":1}}`,
		`not json`,
		`{"level":"notice","msg":"stats","stats":{"bytes":50,"elapsedTime":3,"totalBytes":200,"transfers":2,"totalTransfers":4,"eta":7}}`,
	}
	cur, total, lastErr := parseRun(lines, 2)
	if cur == nil || cur.Step != 1 || cur.Steps != 2 || cur.Bytes != 50 || cur.ETA == nil || *cur.ETA != 7 {
		t.Fatalf("cur = %+v", cur)
	}
	if total.Bytes != 1050 || total.Transfers != 7 || total.Errors != 1 || total.Elapsed != 23 {
		t.Errorf("total = %+v", total)
	}
	if lastErr != "b.jpg: Failed to copy: permission denied" {
		t.Errorf("lastErr = %q", lastErr)
	}
	failed := []string{
		`{"level":"error","msg":"error reading source root directory: directory not found","object":"Local file system at /srv/nothere"}`,
		`{"level":"error","msg":"not deleting files as there were IO errors","object":"Local file system at /srv/nas"}`,
		`{"level":"error","msg":"Attempt 3/3 failed with 1 errors and: directory not found"}`,
	}
	if _, _, e := parseRun(failed, 1); e != "Local file system at /srv/nothere: error reading source root directory: directory not found" {
		t.Errorf("error of a failed run = %q", e)
	}
	if _, _, e := parseRun(failed[2:], 1); e != "Attempt 3/3 failed with 1 errors and: directory not found" {
		t.Errorf("only the summary = %q", e)
	}
	cur, _, _ = parseRun(lines[:1], 1)
	if !slices.Equal(cur.Current, []string{"a.jpg"}) {
		t.Errorf("current = %v", cur.Current)
	}
	if cur, total, _ := parseRun(nil, 1); cur != nil || total != nil {
		t.Error("no stats, still progress")
	}
}

func TestCalendar(t *testing.T) {
	v := "{ OnCalendar=*-*-* *:00:00 ; next_elapse=Sun 2026-12-13 15:00:00 CET } { OnCalendar=daily ; next_elapse=n/a }"
	if got := calendar(v); got != "*-*-* *:00:00, daily" {
		t.Errorf("calendar = %q", got)
	}
	v = "{ OnCalendar=*-*-* *:00/15:00 ; next_elapse=@1797170400 } { OnCalendar=daily ; next_elapse=@1797120000 }"
	if got := nextElapse(v); got != 1797120000 {
		t.Errorf("nextElapse = %d", got)
	}
	if got := nextElapse("{ OnCalendar=daily ; next_elapse=n/a }"); got != 0 {
		t.Errorf("nextElapse without one = %d", got)
	}
}

func TestAnswerFor(t *testing.T) {
	cases := []struct {
		option string
		def    any
		want   string
	}{
		{"config_is_local", true, "false"},
		{"config_token", nil, "TOK"},
		{"config_change_team_drive", false, "false"},
		{"config_type", "onedrive", "onedrive"},
		{"chunk", float64(8), "8"},
		{"optional", nil, ""},
	}
	for _, c := range cases {
		if got, err := answerFor(c.option, c.def, false, "TOK"); err != nil || got != c.want {
			t.Errorf("answerFor(%s) = %q, %v; want %q", c.option, got, err, c.want)
		}
	}
	if _, err := answerFor("config_driveid", "", true, "TOK"); err == nil {
		t.Error("a required question without a default was answered")
	}
}

// TestFillUsageNoWait: the cached numbers come back at once; while rclone
// about runs, fillUsage does not wait for it and says it is pending.
func TestFillUsageNoWait(t *testing.T) {
	m := NewManager(nil)
	m.about["drive"] = aboutEntry{at: time.Now(), usage: &Usage{Total: 100}}
	list := []Account{{Name: "drive"}}
	if m.fillUsage(list) || list[0].Usage == nil || list[0].Usage.Total != 100 {
		t.Fatalf("fresh cache: %+v", list[0])
	}

	m.about["drive"] = aboutEntry{at: time.Now().Add(-time.Hour), usage: &Usage{Total: 100}}
	m.refreshing = make(chan struct{}) // a refresh that never ends
	start := time.Now()
	list = []Account{{Name: "drive"}}
	if !m.fillUsage(list) || list[0].Usage == nil {
		t.Fatalf("stale cache: %+v", list[0])
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("waited %v for rclone", d)
	}
}

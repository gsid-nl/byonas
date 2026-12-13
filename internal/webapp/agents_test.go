package webapp

import (
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

func TestPairingCode(t *testing.T) {
	s := openAgents(slog.Default(), "")
	now := time.Now()
	s.now = func() time.Time { return now }
	p := s.newPairing("laptop")
	if len(p.Code) != 11 || p.Code[5] != '-' {
		t.Fatalf("code %q", p.Code)
	}
	// Typed in lowercase, without the dash: still the code.
	if name, ok := s.takePairing(strings.ToLower(strings.ReplaceAll(p.Code, "-", ""))); !ok || name != "laptop" {
		t.Fatalf("took %q %v", name, ok)
	}
	if _, ok := s.takePairing(p.Code); ok {
		t.Error("a code works twice")
	}
	p = s.newPairing("laptop")
	now = now.Add(PairingValid + time.Second)
	if _, ok := s.takePairing(p.Code); ok {
		t.Error("an expired code works")
	}
}

func TestAgentCheckinKeepsState(t *testing.T) {
	file := filepath.Join(t.TempDir(), "agents.json")
	s := openAgents(slog.Default(), file)
	token := newAgentToken()
	s.add("laptop", &agentRecord{TokenHash: tokenKey(token), Settings: agentproto.DefaultSettings("linux")})
	if _, ok := s.byToken("wrong"); ok {
		t.Fatal("wrong token accepted")
	}
	name, ok := s.byToken(token)
	if !ok || name != "laptop" {
		t.Fatalf("byToken: %q %v", name, ok)
	}
	s.runNow("laptop")
	end := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	resp, hold := s.checkin("laptop", agentproto.CheckinRequest{Hostname: "lt", OS: "linux", Last: &agentproto.Run{End: end, OK: true}, WaitSeconds: 25})
	if !resp.RunNow || resp.Settings.EveryHours != 24 || hold {
		t.Errorf("first checkin: %+v, hold %v", resp, hold)
	}
	if resp, _ := s.checkin("laptop", agentproto.CheckinRequest{}); resp.RunNow {
		t.Error("run now given twice")
	}
	again := openAgents(slog.Default(), file)
	if rec := again.machines["laptop"]; rec == nil || rec.Last == nil || !rec.Last.End.Equal(end) {
		t.Errorf("not kept over a restart: %+v", rec)
	}
}

// TestAgentHold: a check-in with nothing for the agent is held, and a
// stop or a folder to list wakes it and goes along with the answer.
func TestAgentHold(t *testing.T) {
	s := openAgents(slog.Default(), "")
	s.add("pc", &agentRecord{Settings: agentproto.DefaultSettings("linux")})
	if _, hold := s.checkin("pc", agentproto.CheckinRequest{WaitSeconds: 25}); !hold {
		t.Error("nothing to say, not held")
	}
	if _, hold := s.checkin("pc", agentproto.CheckinRequest{}); hold {
		t.Error("an old agent (no wait_seconds) was held")
	}
	if s.stopNow("pc") {
		t.Error("stop without a running backup")
	}
	start := time.Now()
	s.checkin("pc", agentproto.CheckinRequest{Running: &start, WaitSeconds: 10})
	if !s.stopNow("pc") {
		t.Fatal("stop of a running backup refused")
	}
	select {
	case <-s.pokeChan("pc"):
	default:
		t.Error("stop did not wake the agent")
	}
	s.askFolder("pc", "/home")
	resp, hold := s.checkin("pc", agentproto.CheckinRequest{Running: &start, WaitSeconds: 10})
	if hold || !resp.Stop || !slices.Equal(resp.List, []string{"/home"}) {
		t.Errorf("answer: %+v, hold %v", resp, hold)
	}
	if resp, _ := s.checkin("pc", agentproto.CheckinRequest{Running: &start}); resp.Stop {
		t.Error("stop handed out twice")
	}
	if !s.info()["pc"].Stopping {
		t.Error("not shown as stopping")
	}
	if _, ok := s.folder("pc", "/home"); ok {
		t.Error("an answer before the agent gave one")
	}
	s.checkin("pc", agentproto.CheckinRequest{Folders: []agentproto.Folder{{Path: "/home", Dirs: []agentproto.Dir{{Name: "guido", Path: "/home/guido"}}}}})
	if f, ok := s.folder("pc", "/home"); !ok || len(f.Dirs) != 1 {
		t.Errorf("folder = %+v, %v", f, ok)
	}
	if resp, _ := s.checkin("pc", agentproto.CheckinRequest{}); resp.Stop || len(resp.List) != 0 {
		t.Errorf("after the backup ended and the folder came: %+v", resp)
	}
}

func TestCheckSettings(t *testing.T) {
	ok := agentproto.DefaultSettings("linux")
	if msg := checkSettings(ok); msg != "" {
		t.Errorf("defaults refused: %s", msg)
	}
	for _, bad := range []agentproto.Settings{
		{EveryHours: 24},
		{Paths: []string{"--password-command=sh"}, EveryHours: 24},
		{Paths: []string{"/home"}, Excludes: []string{"a\nb"}, EveryHours: 24},
		{Paths: []string{"/home"}, EveryHours: 0},
	} {
		if checkSettings(bad) == "" {
			t.Errorf("%+v accepted", bad)
		}
	}
}

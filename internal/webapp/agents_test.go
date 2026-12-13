package webapp

import (
	"log/slog"
	"path/filepath"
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
	resp := s.checkin("laptop", agentproto.CheckinRequest{Hostname: "lt", OS: "linux", Last: &agentproto.Run{End: end, OK: true}})
	if !resp.RunNow || resp.Settings.EveryHours != 24 {
		t.Errorf("first checkin: %+v", resp)
	}
	if s.checkin("laptop", agentproto.CheckinRequest{}).RunNow {
		t.Error("run now given twice")
	}
	again := openAgents(slog.Default(), file)
	if rec := again.machines["laptop"]; rec == nil || rec.Last == nil || !rec.Last.End.Equal(end) {
		t.Errorf("not kept over a restart: %+v", rec)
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

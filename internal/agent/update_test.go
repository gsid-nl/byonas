//go:build !windows

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// TestReplace: the new agent is fetched, checked and put in place, the old
// one kept next to it; a wrong sha256 or version changes nothing.
func TestReplace(t *testing.T) {
	newer := "#!/bin/sh\necho 0.2.0\n"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != agentproto.AgentPath+"byonas-agent-linux-amd64" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(newer))
	}))
	defer srv.Close()
	fp := sha256.Sum256(srv.Certificate().Raw)
	a := &Agent{Log: slog.New(slog.DiscardHandler), cfg: &Config{URL: srv.URL, Fingerprint: hex.EncodeToString(fp[:])}, now: time.Now}

	exe := filepath.Join(t.TempDir(), "byonas-agent")
	os.WriteFile(exe, []byte("old"), 0o755)
	sum := sha256.Sum256([]byte(newer))
	u := agentproto.Update{Version: "0.2.0", File: "byonas-agent-linux-amd64", Size: int64(len(newer)), SHA256: hex.EncodeToString(sum[:])}

	bad := u
	bad.SHA256 = strings.Repeat("0", 64)
	if err := a.replace(context.Background(), bad, exe); err == nil {
		t.Error("a wrong sha256 is taken")
	}
	bad = u
	bad.Version = "0.3.0"
	if err := a.replace(context.Background(), bad, exe); err == nil {
		t.Error("a program of another version is taken")
	}
	if b, _ := os.ReadFile(exe); string(b) != "old" {
		t.Fatalf("the agent changed after a failed update: %q", b)
	}
	if err := a.replace(context.Background(), u, exe); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != newer {
		t.Errorf("not in place: %q", b)
	}
	if b, _ := os.ReadFile(exe + ".old"); string(b) != "old" {
		t.Errorf("the old agent is not kept: %q", b)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".byonas-agent-new-*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestCanUpdate(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	a := &Agent{now: func() time.Time { return now }}
	u := &agentproto.Update{Version: "0.2.0"}
	if !a.canUpdate(u) || a.canUpdate(nil) {
		t.Fatal("idle agent")
	}
	a.running = &now
	if a.canUpdate(u) {
		t.Error("updates during a backup")
	}
	a.running = nil
	a.updateFailed, a.updateFailedAt = "0.2.0", now.Add(-10*time.Minute)
	if a.canUpdate(u) {
		t.Error("tries a failed update again at once")
	}
	if !a.canUpdate(&agentproto.Update{Version: "0.2.1"}) {
		t.Error("a newer version waits for an older failure")
	}
}

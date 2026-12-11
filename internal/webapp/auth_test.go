package webapp

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

func TestLoginFlow(t *testing.T) {
	h := newHandler(quiet, &rpc.Client{Socket: fakeDaemon(t, nil)}, fstest.MapFS{}, Options{})

	if rec := get(t, h, "/api/overview"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview without session: status %d, want 401", rec.Code)
	}
	rec, cookie := logIn(t, h, "guido", "right")
	if rec.Code != http.StatusOK || cookie == nil || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("login: status %d, cookie %+v", rec.Code, cookie)
	}
	if rec := get(t, h, "/api/session", cookie); rec.Code != http.StatusOK {
		t.Fatalf("session: status %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	req.AddCookie(cookie)
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != http.StatusNoContent {
		t.Fatalf("logout: status %d", out.Code)
	}
	if rec := get(t, h, "/api/overview", cookie); rec.Code != http.StatusUnauthorized {
		t.Fatalf("overview after logout: status %d, want 401", rec.Code)
	}
}

func TestLoginRefusals(t *testing.T) {
	h := newHandler(quiet, &rpc.Client{Socket: fakeDaemon(t, nil)}, fstest.MapFS{}, Options{})
	cases := []struct {
		name, user, password string
		mod                  func(*http.Request)
		status               int
	}{
		{"wrong password", "guido", "wrong", nil, http.StatusUnauthorized},
		{"not admin", "visitor", "right", nil, http.StatusForbidden},
		{"impossible user name", "-x", "right", nil, http.StatusUnauthorized},
		{"cross-site", "guido", "right", func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }, http.StatusForbidden},
		{"other origin", "guido", "right", func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }, http.StatusForbidden},
		{"form post", "guido", "right", func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, http.StatusForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mods []func(*http.Request)
			if c.mod != nil {
				mods = append(mods, c.mod)
			}
			rec, cookie := logIn(t, h, c.user, c.password, mods...)
			if rec.Code != c.status || cookie != nil {
				t.Fatalf("status %d (cookie %v), want %d", rec.Code, cookie != nil, c.status)
			}
		})
	}
}

func TestLoginThrottle(t *testing.T) {
	h := newHandler(quiet, &rpc.Client{Socket: fakeDaemon(t, nil)}, fstest.MapFS{}, Options{})
	for i := 0; i < failLimit; i++ {
		if rec, _ := logIn(t, h, "guido", "wrong"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("try %d: status %d", i, rec.Code)
		}
	}
	rec, cookie := logIn(t, h, "guido", "right")
	if rec.Code != http.StatusTooManyRequests || cookie != nil || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("after %d failures: status %d, want 429 with Retry-After", failLimit, rec.Code)
	}
}

func TestSessionExpiry(t *testing.T) {
	s := newSessions()
	now := time.Now()
	s.now = func() time.Time { return now }
	token := s.create("guido")

	now = now.Add(sessionIdle - time.Minute)
	if _, ok := s.get(token); !ok {
		t.Fatal("session gone before the idle timeout")
	}
	now = now.Add(sessionIdle + time.Minute)
	if _, ok := s.get(token); ok {
		t.Fatal("session still there after the idle timeout")
	}

	token = s.create("guido")
	for i := 0; i < 15; i++ { // in use every 12 hours, for 7.5 days
		now = now.Add(sessionIdle - time.Minute)
		s.get(token)
	}
	if _, ok := s.get(token); ok {
		t.Fatal("session outlived sessionMax")
	}
}

func TestSessionsSurviveARestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sessions.json")
	s := openSessions(quiet, file)
	kept := s.create("guido")
	gone := s.create("guido")
	s.delete(gone)

	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), kept) {
		t.Fatal("the file holds a token")
	}
	if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, want 0600", fi.Mode().Perm())
	}

	s = openSessions(quiet, file) // byonas-web restarted
	if user, ok := s.get(kept); !ok || user != "guido" {
		t.Fatal("session lost in the restart")
	}
	if _, ok := s.get(gone); ok {
		t.Fatal("logged-out session back after the restart")
	}

	os.WriteFile(file, []byte("not json"), 0o600)
	if s = openSessions(quiet, file); len(s.m) != 0 {
		t.Fatal("sessions from a broken file")
	}
}

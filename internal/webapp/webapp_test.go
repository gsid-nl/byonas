package webapp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/iotest"
	"time"

	"github.com/gsid-nl/byonas/internal/alerts"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/login"
	"github.com/gsid-nl/byonas/internal/mdraid"
	"github.com/gsid-nl/byonas/internal/mounts"
	"github.com/gsid-nl/byonas/internal/overview"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/services"
	"github.com/gsid-nl/byonas/internal/shares"
	"github.com/gsid-nl/byonas/internal/stacks"
	"github.com/gsid-nl/byonas/internal/storage"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/internal/zfs"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// accountRefused makes the fake byonasd refuse auth.account for a user, as
// for a locked account.
var accountRefused = map[string]bool{}

// fakeDaemon serves the two overview actions on a temporary socket.
func fakeDaemon(t *testing.T, pools []zfs.Pool) string {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "d.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := rpc.NewServer(quiet, time.Second)
	srv.Handle("system.info", func(context.Context, json.RawMessage) (any, error) {
		return system.Info{Hostname: "nas"}, nil
	})
	srv.Handle("pools.list", func(context.Context, json.RawMessage) (any, error) {
		return pools, nil
	})
	srv.Handle("disks.list", func(context.Context, json.RawMessage) (any, error) {
		return []disks.Disk{{Name: "sda", SMART: &disks.SMART{Available: true, Passed: true}}}, nil
	})
	srv.Handle("datasets.list", func(context.Context, json.RawMessage) (any, error) {
		return []zfs.Dataset{{Name: "storage", Available: 1, Schedule: zfs.Prop{Value: "-"}}}, nil
	})
	srv.Handle("snapshots.list", func(context.Context, json.RawMessage) (any, error) {
		return []zfs.Snapshot{}, nil
	})
	srv.Handle("snapshots.status", func(context.Context, json.RawMessage) (any, error) {
		return schedule.Status{TimerActive: true}, nil
	})
	srv.Handle("arrays.list", func(context.Context, json.RawMessage) (any, error) {
		return []mdraid.Array{{Name: "md0", Active: true, Disks: 2, Working: 1}}, nil
	})
	srv.Handle("filesystems.list", func(context.Context, json.RawMessage) (any, error) {
		return []mounts.Filesystem{{Mount: "/", Type: "ext4", Size: 100, Used: 10, Free: 90}}, nil
	})
	srv.Handle("auth.login", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a login.Args
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		switch {
		case a.User == "guido" && a.Password == "right":
			return login.Result{OK: true, User: "guido"}, nil
		case a.User == "visitor" && a.Password == "right":
			return login.Result{Reason: login.ReasonNotAdmin}, nil
		}
		return login.Result{Reason: login.ReasonDenied}, nil
	})
	srv.Handle("pools.scrub", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a storage.ScrubArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		switch {
		case a.Pool != "tank":
			return nil, rpc.BadRequest("no pool named %s", a.Pool)
		case a.Stop:
			return nil, &rpc.Error{Code: rpc.CodeFailed, Message: "cannot cancel scrubbing tank: there is no active scrub"}
		}
		return struct{}{}, nil
	})
	srv.HandleStream("backup.dump", func(_ context.Context, raw json.RawMessage) (any, io.ReadCloser, error) {
		var a backup.DumpArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, nil, err
		}
		if a.Path == "/missing" {
			return nil, nil, rpc.BadRequest("/missing is not in this backup")
		}
		var r io.Reader = strings.NewReader("contents of " + a.Path)
		if a.Path == "/broken" {
			r = io.MultiReader(r, iotest.ErrReader(&rpc.Error{Code: rpc.CodeFailed, Message: "restic dump: pack missing"}))
		}
		return backup.Download{Filename: "Lettre à Anne.txt", ContentType: "text/plain"}, io.NopCloser(r), nil
	})
	srv.Handle("stacks.list", func(context.Context, json.RawMessage) (any, error) {
		return nil, rpc.Unavailable("Docker is not installed or not running")
	})
	srv.Handle("stacks.save", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a stacks.ComposeArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Stack != "hello" || len(a.Content) < 200<<10 {
			return nil, rpc.BadRequest("got stack %s, %d bytes", a.Stack, len(a.Content))
		}
		return struct{}{}, nil
	})
	srv.Handle("services.action", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a services.ActionArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Unit != "docker.service" || a.Action != "restart" {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("alerts.mail", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a alerts.MailArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Host != "smtp.example.com" || a.Password != "secret" || a.To != "me@example.com" {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("shares.set", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a shares.SetArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Path != "/tank/media files" || len(a.Clients) != 1 {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("pools.grow", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a storage.GrowArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Pool != "tank" || a.How != "cache" {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("stacks.check", func(_ context.Context, raw json.RawMessage) (any, error) {
		return struct{}{}, rpc.DecodeArgs(raw, &struct{}{})
	})
	srv.Handle("stacks.action", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a stacks.ActionArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Stack != "hello" || a.Action != "update" {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("datasets.set", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a storage.SetArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Name != "tank/media" || a.Compression == nil || *a.Compression != "zstd" {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("snapshots.destroy", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a storage.DestroySnapshotArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if a.Name != "tank/media@one" {
			return nil, rpc.BadRequest("got %s", raw)
		}
		return struct{}{}, nil
	})
	srv.Handle("auth.account", func(_ context.Context, raw json.RawMessage) (any, error) {
		var a login.AccountArgs
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if accountRefused[a.User] {
			return login.Result{Reason: login.ReasonDenied}, nil
		}
		return login.Result{OK: true, User: a.User}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return socket
}

func get(t *testing.T, h http.Handler, target string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// logIn posts a login and returns the response and the session cookie, if any.
func logIn(t *testing.T, h http.Handler, user, password string, mod ...func(*http.Request)) (*httptest.ResponseRecorder, *http.Cookie) {
	t.Helper()
	body := `{"user":"` + user + `","password":"` + password + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for _, m := range mod {
		m(req)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == sessionCookie && c.Value != "" {
			return rec, c
		}
	}
	return rec, nil
}

func TestOverview(t *testing.T) {
	socket := fakeDaemon(t, []zfs.Pool{{Name: "storage", Size: 10, Alloc: 9, Health: "ONLINE"}})
	h := newHandler(quiet, &rpc.Client{Socket: socket}, fstest.MapFS{}, Options{})
	_, cookie := logIn(t, h, "guido", "right")
	if cookie == nil {
		t.Fatal("no session cookie")
	}

	rec := get(t, h, "/api/overview", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var o overview.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
		t.Fatal(err)
	}
	if o.System.Hostname != "nas" || o.Safe || len(o.Pools) != 1 || o.Pools[0].UsedPercent != 90 ||
		len(o.Arrays) != 1 || o.Arrays[0].State != "degraded" || len(o.Filesystems) != 1 || len(o.Attention) != 2 || len(o.Notes) != 2 {
		t.Fatalf("unexpected overview: %+v", o)
	}
}

func TestOverviewDaemonDown(t *testing.T) {
	a := newHandler(quiet, &rpc.Client{Socket: filepath.Join(t.TempDir(), "none.sock")}, fstest.MapFS{}, Options{})
	if rec, _ := logIn(t, a, "guido", "right"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("login: status %d, want 503", rec.Code)
	}
}

func TestSPA(t *testing.T) {
	static := fstest.MapFS{
		"index.html":      {Data: []byte("app")},
		"assets/app-1.js": {Data: []byte("js")},
	}
	h := newHandler(quiet, &rpc.Client{}, static, Options{})

	cases := []struct {
		target, body, cache string
	}{
		{"/", "app", "no-cache"},
		{"/pools/storage", "app", "no-cache"},
		{"/assets/app-1.js", "js", "public, max-age=31536000, immutable"},
	}
	for _, c := range cases {
		rec := get(t, h, c.target)
		if rec.Code != http.StatusOK || rec.Body.String() != c.body || rec.Header().Get("Cache-Control") != c.cache {
			t.Errorf("%s: status %d body %q cache %q", c.target, rec.Code, rec.Body, rec.Header().Get("Cache-Control"))
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no CSP header", c.target)
		}
	}
	if rec := get(t, h, "/api/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("/api/nope: status %d, want 404", rec.Code)
	}
}

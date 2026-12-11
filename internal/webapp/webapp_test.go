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
	"testing"
	"testing/fstest"
	"time"

	"github.com/gsid-nl/byonas/internal/mdraid"
	"github.com/gsid-nl/byonas/internal/mounts"
	"github.com/gsid-nl/byonas/internal/overview"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/internal/zfs"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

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
	srv.Handle("arrays.list", func(context.Context, json.RawMessage) (any, error) {
		return []mdraid.Array{{Name: "md0", Active: true, Disks: 2, Working: 1}}, nil
	})
	srv.Handle("filesystems.list", func(context.Context, json.RawMessage) (any, error) {
		return []mounts.Filesystem{{Mount: "/", Type: "ext4", Size: 100, Used: 10, Free: 90}}, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go srv.Serve(ctx, ln)
	return socket
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func TestOverview(t *testing.T) {
	socket := fakeDaemon(t, []zfs.Pool{{Name: "storage", Size: 10, Alloc: 9, Health: "ONLINE"}})
	h := newHandler(quiet, &rpc.Client{Socket: socket}, fstest.MapFS{})

	rec := get(t, h, "/api/overview")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var o overview.Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &o); err != nil {
		t.Fatal(err)
	}
	if o.System.Hostname != "nas" || o.Safe || len(o.Pools) != 1 || o.Pools[0].UsedPercent != 90 ||
		len(o.Arrays) != 1 || o.Arrays[0].State != "degraded" || len(o.Filesystems) != 1 || len(o.Attention) != 2 {
		t.Fatalf("unexpected overview: %+v", o)
	}
}

func TestOverviewDaemonDown(t *testing.T) {
	h := newHandler(quiet, &rpc.Client{Socket: filepath.Join(t.TempDir(), "none.sock")}, fstest.MapFS{})
	if rec := get(t, h, "/api/overview"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
}

func TestSPA(t *testing.T) {
	static := fstest.MapFS{
		"index.html":      {Data: []byte("app")},
		"assets/app-1.js": {Data: []byte("js")},
	}
	h := newHandler(quiet, &rpc.Client{}, static)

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

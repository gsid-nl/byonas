package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/foldersync"
)

func TestRemoteErr(t *testing.T) {
	changed := &HTTPError{Status: http.StatusConflict, Message: "x changed", Code: foldersync.CodeChanged}
	if err := remoteErr(changed); !errors.Is(err, foldersync.ErrChanged) {
		t.Errorf("409 changed: %v", err)
	}
	if err := remoteErr(&HTTPError{Status: http.StatusBadGateway, Message: "byonasd"}); !errors.Is(err, foldersync.ErrOffline) {
		t.Errorf("502: %v", err)
	}
	bad := &HTTPError{Status: http.StatusBadRequest, Message: "no such path"}
	if err := remoteErr(bad); err != bad {
		t.Errorf("400: %v", err)
	}
	if err := remoteErr(errors.New("connection refused")); !errors.Is(err, foldersync.ErrOffline) {
		t.Errorf("network: %v", err)
	}
	if err := remoteErr(context.Canceled); err != context.Canceled {
		t.Errorf("canceled: %v", err)
	}
}

func TestArchiveFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state", "sync-a.json")
	got, err := loadArchive(file)
	if err != nil || len(got) != 0 {
		t.Fatalf("missing archive: %v %v", got, err)
	}
	want := map[string]foldersync.Pair{"a/b.txt": {Local: foldersync.Entry{Size: 3, MTime: 7, Hash: "h"}, Remote: foldersync.Entry{Size: 3, MTime: 8}}}
	if err := saveArchive(file, want); err != nil {
		t.Fatal(err)
	}
	if got, err = loadArchive(file); err != nil || got["a/b.txt"] != want["a/b.txt"] {
		t.Fatalf("got %v %v", got, err)
	}
}

// TestHTTPRemote runs the remote against a server that answers as
// byonas-web does, over the pinned certificate.
func TestHTTPRemote(t *testing.T) {
	var put struct {
		query  string
		expect string
		body   string
		length int64
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+agentproto.SyncFilePath, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.URL.Query().Get("sync") != "s1" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("path") == "gone.txt" {
			w.WriteHeader(http.StatusConflict)
			w.Write([]byte(`{"error":"gone.txt changed","code":"changed"}`))
			return
		}
		w.Header().Set(agentproto.EntryHeader, `{"kind":0,"size":5,"mtime":42}`)
		w.Write([]byte("hello"))
	})
	mux.HandleFunc("PUT "+agentproto.SyncFilePath, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		put.query, put.expect, put.body, put.length = r.URL.RawQuery, r.Header.Get(agentproto.ExpectHeader), string(b), r.ContentLength
		w.Write([]byte(`{"kind":0,"size":2,"mtime":9}`))
	})
	mux.HandleFunc("POST "+agentproto.SyncDeletePath, func(w http.ResponseWriter, r *http.Request) {
		var args foldersync.DeleteArgs
		json.NewDecoder(r.Body).Decode(&args)
		if args.Sync != "s1" || args.Path != "old.txt" || args.Expect.Size != 4 {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	sum := sha256.Sum256(srv.Certificate().Raw)
	h := newHTTPRemote(&Config{URL: srv.URL, Token: "tok", Fingerprint: hex.EncodeToString(sum[:])}, "s1")
	ctx := context.Background()

	e, body, err := h.Get(ctx, "a b.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(body)
	body.Close()
	if string(data) != "hello" || e.Size != 5 || e.MTime != 42 {
		t.Errorf("get: %q %+v", data, e)
	}
	if _, _, err := h.Get(ctx, "gone.txt"); !errors.Is(err, foldersync.ErrChanged) {
		t.Errorf("get of a changed file: %v", err)
	}

	expect := &foldersync.Entry{Size: 1, MTime: 3}
	out, err := h.Put(ctx, "dir/x.txt", foldersync.Entry{Size: 2, MTime: 9}, "abc", expect, strings.NewReader("hi"))
	if err != nil || out.Size != 2 || out.MTime != 9 {
		t.Fatalf("put: %+v %v", out, err)
	}
	if put.body != "hi" || put.length != 2 || put.expect != `{"kind":0,"size":1,"mtime":3}` ||
		put.query != "mtime=9&path=dir%2Fx.txt&sha256=abc&size=2&sync=s1" {
		t.Errorf("put sent %+v", put)
	}

	if err := h.Delete(ctx, "old.txt", foldersync.Entry{Size: 4}); err != nil {
		t.Errorf("delete: %v", err)
	}
}

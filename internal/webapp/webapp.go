// Package webapp is the HTTP side of byonas-web: a small JSON API that asks
// byonasd for everything, and the embedded Vue app. Every API call except
// login needs a session; the app itself (static files) does not.
package webapp

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"time"

	"github.com/gsid-nl/byonas/internal/overview"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/web"
)

// callTimeout bounds one page load. zpool answers in milliseconds; a pool
// that takes longer than this is itself something to show.
const callTimeout = 30 * time.Second

type app struct {
	log        *slog.Logger
	daemon     *rpc.Client
	static     fs.FS
	sessions   *sessions
	throttle   *throttle
	loginSlots chan struct{}
}

// NewHandler returns the complete handler: /api/* and the app around it.
func NewHandler(log *slog.Logger, socket string) http.Handler {
	return newHandler(log, &rpc.Client{Socket: socket}, web.Dist())
}

func newHandler(log *slog.Logger, daemon *rpc.Client, static fs.FS) http.Handler {
	a := &app{
		log:        log,
		daemon:     daemon,
		static:     static,
		sessions:   newSessions(),
		throttle:   newThrottle(),
		loginSlots: make(chan struct{}, maxConcurrentLogins),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.logout)
	mux.HandleFunc("GET /api/session", a.session)
	mux.HandleFunc("GET /api/overview", a.requireSession(a.overview))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, apiError{Error: "no such endpoint"})
	})
	mux.HandleFunc("/", a.spa)
	return securityHeaders(mux)
}

type apiError struct {
	Error string `json:"error"`
}

func (a *app) overview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()

	var info system.Info
	if err := a.daemon.Call(ctx, "system.info", nil, &info); err != nil {
		// Without byonasd there is nothing to show at all, not even the
		// hostname. Say so plainly instead of an empty overview.
		a.log.Warn("byonasd unreachable", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "byonasd is not answering. Is the byonasd service running?"})
		return
	}
	in := overview.Input{System: info}
	in.PoolsErr = a.daemon.Call(ctx, "pools.list", nil, &in.Pools)
	in.ArraysErr = a.daemon.Call(ctx, "arrays.list", nil, &in.Arrays)
	in.FilesystemsErr = a.daemon.Call(ctx, "filesystems.list", nil, &in.Filesystems)
	writeJSON(w, http.StatusOK, overview.Build(in))
}

// spa serves the built app. Paths that are not a file get index.html, so the
// app can have its own routes.
func (a *app) spa(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := path.Clean(r.URL.Path)[1:]
	if name == "" {
		name = "index.html"
	}
	if fi, err := fs.Stat(a.static, name); err != nil || fi.IsDir() {
		name = "index.html"
	}
	if _, err := fs.Stat(a.static, "index.html"); errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "The web app is not built into this binary. Run: make web", http.StatusNotFound)
		return
	}
	if name == "index.html" {
		// A new version must show up on the next load.
		w.Header().Set("Cache-Control", "no-cache")
	} else if path.Dir(name) == "assets" {
		// Vite puts a content hash in every file name under assets/.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, a.static, name)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

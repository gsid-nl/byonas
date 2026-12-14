package webapp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/login"
	"github.com/gsid-nl/byonas/internal/rpc"
)

const (
	sessionCookie = "byonas_session"
	// A session ends after this long without a request, and in any case
	// this long after the login.
	sessionIdle = 12 * time.Hour
	sessionMax  = 7 * 24 * time.Hour

	// A session in use asks byonasd this often whether its account may
	// still log in: a locked or expired account, or one taken out of the
	// admin group, loses its sessions within this time.
	recheckEvery = 5 * time.Minute

	// After failLimit wrong passwords from one address within failWindow,
	// that address waits out the rest of the window.
	failLimit  = 5
	failWindow = 15 * time.Minute

	// PAM delays every wrong password by about two seconds; this caps how
	// many checks run at the same time on top of that.
	maxConcurrentLogins = 4
)

// sessions are kept in memory, and in a file when one is given, so that a
// restart or an upgrade of byonas-web does not log everyone out. The file
// holds the sha256 of each token, never a token itself: whoever reads it
// cannot log in with it. It is 0600 in byonas-web's own state directory.
type sessions struct {
	mu    sync.Mutex
	m     map[string]*session // by sha256 of the token
	now   func() time.Time
	file  string
	saved time.Time
	log   *slog.Logger
}

// saveEvery is how often a session being used is written back, so its idle
// time survives a restart; a login or logout is written at once.
const saveEvery = 5 * time.Minute

type sessionRecord struct {
	Key     string    `json:"key"`
	User    string    `json:"user"`
	Created time.Time `json:"created"`
	Seen    time.Time `json:"seen"`
}

// openSessions returns the sessions saved in file; "" keeps them in memory
// only. A file that cannot be read means everyone logs in again, nothing
// worse.
func openSessions(log *slog.Logger, file string) *sessions {
	s := newSessions()
	s.file, s.log = file, log
	if file == "" {
		return s
	}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return s
	}
	var recs []sessionRecord
	if err == nil {
		err = json.Unmarshal(b, &recs)
	}
	if err != nil {
		log.Warn("saved sessions not read; everyone logs in again", "err", err)
		return s
	}
	now := s.now()
	for _, r := range recs {
		v := &session{user: r.User, created: r.Created, seen: r.Seen}
		if len(r.Key) == sha256.Size*2 && r.User != "" && !s.expired(v, now) {
			s.m[r.Key] = v
		}
	}
	return s
}

// save writes the sessions to the file. s.mu is held.
func (s *sessions) save() {
	if s.file == "" {
		return
	}
	s.saved = s.now()
	recs := make([]sessionRecord, 0, len(s.m))
	for k, v := range s.m {
		recs = append(recs, sessionRecord{Key: k, User: v.user, Created: v.created, Seen: v.seen})
	}
	b, err := json.Marshal(recs)
	if err == nil {
		tmp := s.file + ".tmp"
		if err = os.WriteFile(tmp, b, 0o600); err == nil {
			err = os.Rename(tmp, s.file)
		}
	}
	if err != nil {
		s.log.Warn("sessions not saved; a restart will log everyone out", "err", err)
	}
}

type session struct {
	user    string
	created time.Time
	seen    time.Time
	// checked is when byonasd last said the account may log in; zero for
	// a session read back from the file.
	checked time.Time
}

func newSessions() *sessions {
	return &sessions{m: map[string]*session{}, now: time.Now}
}

func tokenKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (s *sessions) create(user string) string {
	b := make([]byte, 32)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, v := range s.m {
		if s.expired(v, now) {
			delete(s.m, k)
		}
	}
	s.m[tokenKey(token)] = &session{user: user, created: now, seen: now, checked: now}
	s.save()
	return token
}

func (s *sessions) expired(v *session, now time.Time) bool {
	return now.Sub(v.seen) > sessionIdle || now.Sub(v.created) > sessionMax
}

// get returns the user of a live session and marks it as used.
func (s *sessions) get(token string) (string, bool) {
	user, _, ok := s.lookup(token)
	return user, ok
}

// lookup is get, and also says whether the account is due to be checked
// again.
func (s *sessions) lookup(token string) (string, bool, bool) {
	if token == "" {
		return "", false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	k := tokenKey(token)
	v, ok := s.m[k]
	if !ok {
		return "", false, false
	}
	now := s.now()
	if s.expired(v, now) {
		delete(s.m, k)
		return "", false, false
	}
	v.seen = now
	if now.Sub(s.saved) > saveEvery {
		s.save()
	}
	return v.user, now.Sub(v.checked) >= recheckEvery, true
}

// checked notes that byonasd said the session's account may log in.
func (s *sessions) checked(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.m[tokenKey(token)]; ok {
		v.checked = s.now()
	}
}

func (s *sessions) delete(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, tokenKey(token))
	s.save()
}

// throttle counts wrong passwords per client address.
type throttle struct {
	mu  sync.Mutex
	m   map[string]*failures
	now func() time.Time
}

type failures struct {
	n     int
	first time.Time
}

func newThrottle() *throttle {
	return &throttle{m: map[string]*failures{}, now: time.Now}
}

// throttleKey is what the failures count against: the address, and for
// IPv6 its /64, which one machine can fill with addresses of its own.
func throttleKey(addr string) string {
	ip, err := netip.ParseAddr(addr)
	if err != nil || ip.Unmap().Is4() {
		return addr
	}
	p, _ := ip.Prefix(64)
	return p.String()
}

// wait returns how long addr must wait before the next try, or 0.
func (t *throttle) wait(addr string) time.Duration {
	addr = throttleKey(addr)
	t.mu.Lock()
	defer t.mu.Unlock()
	f, ok := t.m[addr]
	if !ok {
		return 0
	}
	left := failWindow - t.now().Sub(f.first)
	if left <= 0 {
		delete(t.m, addr)
		return 0
	}
	if f.n >= failLimit {
		return left
	}
	return 0
}

func (t *throttle) fail(addr string) {
	addr = throttleKey(addr)
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for k, v := range t.m {
		if now.Sub(v.first) > failWindow {
			delete(t.m, k)
		}
	}
	if f, ok := t.m[addr]; ok {
		f.n++
		return
	}
	t.m[addr] = &failures{n: 1, first: now}
}

func (t *throttle) reset(addr string) {
	addr = throttleKey(addr)
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.m, addr)
}

type loginRequest struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

type sessionResponse struct {
	User string `json:"user"`
	Name string `json:"name,omitempty"` // the full name, when the account has one
	// ReadOnly: byonasd runs read-only, so every change is refused.
	ReadOnly bool `json:"read_only,omitempty"`
}

// sessionOf is the session as the page gets it, with byonasd's mode.
func (a *app) sessionOf(r *http.Request, user string) sessionResponse {
	s := sessionFor(user)
	var mode struct {
		ReadOnly bool `json:"read_only"`
	}
	if a.daemon.Call(r.Context(), "daemon.mode", nil, &mode) == nil {
		s.ReadOnly = mode.ReadOnly
	}
	return s
}

var refusals = map[string]struct {
	status int
	text   string
}{
	login.ReasonDenied:   {http.StatusUnauthorized, "Wrong user name or password."},
	login.ReasonExpired:  {http.StatusForbidden, "This password or account has expired. Log in over SSH to sort it out, then try again."},
	login.ReasonNotAdmin: {http.StatusForbidden, "This account may not manage the NAS: it is not in the admin group (sudo, unless configured otherwise)."},
}

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) || !isJSON(r) {
		writeJSON(w, http.StatusForbidden, apiError{Error: "Cross-site or non-JSON request refused."})
		return
	}
	addr := clientAddr(r)
	if a.tooManyFailures(w, addr) {
		return
	}
	var req loginRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: "Invalid login request."})
		return
	}

	select {
	case a.loginSlots <- struct{}{}:
		defer func() { <-a.loginSlots }()
	default:
		writeJSON(w, http.StatusTooManyRequests, apiError{Error: "Too many logins at once. Try again in a moment."})
		return
	}

	var res login.Result
	err := a.daemon.Call(r.Context(), "auth.login", login.Args{User: req.User, Password: req.Password, Remote: addr}, &res)
	var rpcErr *rpc.Error
	switch {
	case errors.As(err, &rpcErr) && rpcErr.Code == rpc.CodeBadRequest:
		// A user name that cannot exist: the same answer as a wrong password.
		res = login.Result{Reason: login.ReasonDenied}
	case err != nil:
		a.log.Error("login check failed", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "The login could not be checked. Is the byonasd service running?"})
		return
	}

	if !res.OK {
		a.refuse(w, addr, res.Reason)
		return
	}
	a.startSession(w, r, addr, res.User)
}

// tooManyFailures answers 429 when addr has failed too often.
func (a *app) tooManyFailures(w http.ResponseWriter, addr string) bool {
	wait := a.throttle.wait(addr)
	if wait <= 0 {
		return false
	}
	w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
	writeJSON(w, http.StatusTooManyRequests, apiError{Error: "Too many failed logins. Try again in " + strconv.Itoa(int(wait.Minutes())+1) + " minutes."})
	return true
}

// refuse answers a refused login and counts it against addr.
func (a *app) refuse(w http.ResponseWriter, addr, reason string) {
	a.throttle.fail(addr)
	refusal, ok := refusals[reason]
	if !ok {
		refusal = refusals[login.ReasonDenied]
	}
	writeJSON(w, refusal.status, apiError{Error: refusal.text})
}

// startSession logs user in on this browser.
func (a *app) startSession(w http.ResponseWriter, r *http.Request, addr, user string) {
	a.throttle.reset(addr)
	token := a.sessions.create(user)
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   int(sessionMax.Seconds()),
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
	writeJSON(w, http.StatusOK, a.sessionOf(r, user))
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeJSON(w, http.StatusForbidden, apiError{Error: "Cross-site request refused."})
		return
	}
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.sessions.delete(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode,
	})
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) session(w http.ResponseWriter, r *http.Request) {
	user, ok := a.currentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "Not logged in."})
		return
	}
	writeJSON(w, http.StatusOK, a.sessionOf(r, user))
}

// currentUser is the user of the request's session. Every recheckEvery it
// asks byonasd whether the account may still log in, and ends the session
// when it may not. When byonasd does not answer, the session goes on: the
// request itself will need byonasd anyway.
func (a *app) currentUser(r *http.Request) (string, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return "", false
	}
	user, due, ok := a.sessions.lookup(c.Value)
	if !ok || !due {
		return user, ok
	}
	var res login.Result
	if err := a.daemon.Call(r.Context(), "auth.account", login.AccountArgs{User: user, Remote: clientAddr(r), Session: true}, &res); err != nil {
		return user, true
	}
	if !res.OK {
		a.sessions.delete(c.Value)
		a.log.Info("session ended: the account may no longer log in", "user", user, "reason", res.Reason)
		return "", false
	}
	a.sessions.checked(c.Value)
	return user, true
}

// requireSession lets a request through only with a live session.
func (a *app) requireSession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.currentUser(r); !ok {
			writeJSON(w, http.StatusUnauthorized, apiError{Error: "Not logged in."})
			return
		}
		next(w, r)
	}
}

// sameOrigin refuses requests a browser marks as coming from another site.
// With the SameSite=Strict cookie this keeps other sites from acting on the
// NAS through a logged-in browser.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host != r.Host {
			return false
		}
	}
	return true
}

func isJSON(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

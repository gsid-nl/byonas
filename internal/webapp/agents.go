package webapp

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/wireguard"
)

// The machines that run byonas-agent. byonas-web keeps them in
// agents.json in its state folder: per machine the hash of its token, its
// settings and what it said last. A pairing code lives in memory only, for
// PairingValid: a restart of byonas-web asks for a new one.

// PairingValid is how long a pairing code works.
const PairingValid = time.Hour

// codeAlphabet leaves out letters and digits that look alike.
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

type agentRecord struct {
	TokenHash string              `json:"token_hash"`
	Hostname  string              `json:"hostname"`
	OS        string              `json:"os"`
	Version   string              `json:"version"`
	Paired    time.Time           `json:"paired"`
	Settings  agentproto.Settings `json:"settings"`
	Last      *agentproto.Run     `json:"last,omitempty"`
	RunNow    bool                `json:"run_now,omitempty"`
}

type pairing struct {
	name    string
	expires time.Time
}

type agentStore struct {
	log  *slog.Logger
	file string
	now  func() time.Time

	mu       sync.Mutex
	pokeMu   sync.Mutex
	machines map[string]*agentRecord
	seen     map[string]time.Time
	running  map[string]*time.Time
	progress map[string]*agentproto.Progress
	pairings map[string]pairing
	features map[string][]string
	// stop: the page asked to stop the running backup, not handed to the
	// agent yet; stopping: handed out, the backup still ends.
	stop     map[string]bool
	stopping map[string]bool
	// listing: folders the page asked for, not answered yet; folders:
	// the answers.
	listing map[string]map[string]bool
	folders map[string]map[string]agentproto.Folder
	// pokes wake a held check-in: there is something for the agent.
	pokes map[string]chan struct{}
	// restoreReq: a restore the page asked for, handed to the agent
	// until it reports it; restores: what the agent says of its restore.
	restoreReq map[string]*agentproto.Restore
	restores   map[string]*agentproto.RestoreRun
	// syncs: how the agent says its synced folders go.
	syncs map[string][]agentproto.SyncState
	// vpn: how the agent says its VPN goes, see agentvpn.go.
	vpn map[string]*agentproto.VPNState
}

// AgentInfo is what the Backups page shows of a machine's agent.
type AgentInfo struct {
	Hostname string               `json:"hostname"`
	OS       string               `json:"os"`
	Version  string               `json:"version"`
	Paired   time.Time            `json:"paired"`
	Seen     *time.Time           `json:"seen,omitempty"`
	Running  *time.Time           `json:"running,omitempty"`
	Progress *agentproto.Progress `json:"progress,omitempty"`
	Last     *agentproto.Run      `json:"last,omitempty"`
	Settings agentproto.Settings  `json:"settings"`
	RunNow   bool                 `json:"run_now"`
	// Features: what the agent can do beyond the first version.
	Features []string `json:"features"`
	Stopping bool     `json:"stopping,omitempty"`
	// Restore is the restore that runs or ran last; RestorePending one
	// the agent did not pick up yet.
	Restore        *agentproto.RestoreRun `json:"restore,omitempty"`
	RestorePending *agentproto.Restore    `json:"restore_pending,omitempty"`
	// Syncs: how its synced folders go.
	Syncs []agentproto.SyncState `json:"syncs,omitempty"`
	// VPN is how its way home from outside goes, for the VPN page.
	VPN *agentproto.VPNState `json:"vpn,omitempty"`
	// Outdated: byonas serves a newer agent than this one.
	Outdated bool `json:"outdated,omitempty"`
}

// PendingPairing is a code that waits for its machine.
type PendingPairing struct {
	Name    string    `json:"name"`
	Code    string    `json:"code"`
	Expires time.Time `json:"expires"`
}

func openAgents(log *slog.Logger, file string) *agentStore {
	s := &agentStore{log: log, file: file, now: time.Now, machines: map[string]*agentRecord{},
		seen: map[string]time.Time{}, running: map[string]*time.Time{}, progress: map[string]*agentproto.Progress{},
		pairings: map[string]pairing{}, features: map[string][]string{}, stop: map[string]bool{}, stopping: map[string]bool{},
		listing: map[string]map[string]bool{}, folders: map[string]map[string]agentproto.Folder{}, pokes: map[string]chan struct{}{},
		restoreReq: map[string]*agentproto.Restore{}, restores: map[string]*agentproto.RestoreRun{},
		syncs: map[string][]agentproto.SyncState{}, vpn: map[string]*agentproto.VPNState{}}
	if file == "" {
		return s
	}
	b, err := os.ReadFile(file)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			log.Warn("cannot read the agents", "file", file, "err", err)
		}
		return s
	}
	if err := json.Unmarshal(b, &s.machines); err != nil {
		log.Warn("cannot read the agents", "file", file, "err", err)
		s.machines = map[string]*agentRecord{}
	}
	return s
}

// save writes the machines; the caller holds mu.
func (s *agentStore) save() {
	if s.file == "" {
		return
	}
	b, err := json.MarshalIndent(s.machines, "", "  ")
	if err == nil {
		err = writeState(s.file, b)
	}
	if err != nil {
		s.log.Warn("cannot save the agents", "err", err)
	}
}

func writeState(file string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(file), ".agents-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// newPairing makes a code for name; an older code for it stops working.
func (s *agentStore) newPairing(name string) PendingPairing {
	b := make([]byte, 10)
	rand.Read(b)
	code := make([]byte, 0, 11)
	for i, v := range b {
		if i == 5 {
			code = append(code, '-')
		}
		code = append(code, codeAlphabet[int(v)%len(codeAlphabet)])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for c, p := range s.pairings {
		if p.name == name || now.After(p.expires) {
			delete(s.pairings, c)
		}
	}
	p := pairing{name: name, expires: now.Add(PairingValid)}
	s.pairings[normalCode(string(code))] = p
	return PendingPairing{Name: name, Code: string(code), Expires: p.expires}
}

// normalCode is a code as typed, without dashes, spaces and case.
func normalCode(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
}

// takePairing returns the machine of a valid code and makes the code used.
func (s *agentStore) takePairing(code string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := normalCode(code)
	p, ok := s.pairings[c]
	if !ok || s.now().After(p.expires) {
		return "", false
	}
	delete(s.pairings, c)
	return p.name, true
}

// putBack makes a code work again, after the pairing failed on the NAS's
// side.
func (s *agentStore) putBack(code, name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pairings[normalCode(code)] = pairing{name: name, expires: s.now().Add(PairingValid)}
}

func (s *agentStore) pending() []PendingPairing {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PendingPairing{}
	now := s.now()
	for c, p := range s.pairings {
		if now.Before(p.expires) {
			out = append(out, PendingPairing{Name: p.name, Code: c[:5] + "-" + c[5:], Expires: p.expires})
		}
	}
	return out
}

func (s *agentStore) add(name string, rec *agentRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.machines[name] = rec
	s.save()
}

func (s *agentStore) remove(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c, p := range s.pairings {
		if p.name == name {
			delete(s.pairings, c)
		}
	}
	if _, ok := s.machines[name]; ok {
		delete(s.machines, name)
		delete(s.seen, name)
		delete(s.running, name)
		delete(s.progress, name)
		delete(s.features, name)
		delete(s.stop, name)
		delete(s.stopping, name)
		delete(s.listing, name)
		delete(s.folders, name)
		delete(s.syncs, name)
		delete(s.vpn, name)
		delete(s.restoreReq, name)
		delete(s.restores, name)
		s.save()
	}
}

// byToken finds the machine a token belongs to.
func (s *agentStore) byToken(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	key := []byte(tokenKey(token))
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, rec := range s.machines {
		if subtle.ConstantTimeCompare(key, []byte(rec.TokenHash)) == 1 {
			return name, true
		}
	}
	return "", false
}

// checkin keeps what the agent said and answers with its settings. The
// file changes only when something worth keeping does.
func (s *agentStore) checkin(name string, req agentproto.CheckinRequest) (resp agentproto.CheckinResponse, hold bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.machines[name]
	s.seen[name] = s.now()
	s.running[name] = req.Running
	s.progress[name] = req.Progress
	s.features[name] = req.Features
	s.syncs[name] = req.Syncs
	s.vpn[name] = req.VPN
	if req.Running == nil {
		s.progress[name] = nil
		s.stop[name], s.stopping[name] = false, false
	}
	if req.Restore != nil {
		s.restores[name] = req.Restore
		if p := s.restoreReq[name]; p != nil && p.ID == req.Restore.ID {
			delete(s.restoreReq, name)
		}
	}
	for _, f := range req.Folders {
		if s.folders[name] == nil {
			s.folders[name] = map[string]agentproto.Folder{}
		}
		s.folders[name][f.Path] = f
		delete(s.listing[name], f.Path)
	}
	changed := rec.Hostname != req.Hostname || rec.OS != req.OS || rec.Version != req.Version
	rec.Hostname, rec.OS, rec.Version = req.Hostname, req.OS, req.Version
	if req.Last != nil && (rec.Last == nil || !req.Last.End.Equal(rec.Last.End)) {
		rec.Last, changed = req.Last, true
	}
	if changed {
		s.save()
	}
	resp = s.respond(name)
	return resp, req.WaitSeconds > 0 && !resp.RunNow && !resp.Stop && len(resp.List) == 0 && resp.Restore == nil
}

// respond is the answer to a check-in, with s.mu held. Run now is handed
// out once.
func (s *agentStore) respond(name string) agentproto.CheckinResponse {
	rec := s.machines[name]
	if rec == nil {
		return agentproto.CheckinResponse{}
	}
	resp := agentproto.CheckinResponse{Settings: rec.Settings, RunNow: rec.RunNow, Wait: true,
		Stop: s.stop[name] && s.running[name] != nil}
	if resp.Stop {
		// Once, like run now: the agent stops, and says so when it did.
		s.stop[name], s.stopping[name] = false, true
	}
	for p := range s.listing[name] {
		resp.List = append(resp.List, p)
	}
	resp.Restore = s.restoreReq[name]
	slices.Sort(resp.List)
	if rec.RunNow {
		rec.RunNow = false
		s.save()
	}
	return resp
}

// answer is the answer to a check-in byonas held: what came up while it
// waited.
func (s *agentStore) answer(name string) agentproto.CheckinResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.respond(name)
}

// poke wakes the agent's held check-in, or the next one.
func (s *agentStore) poke(name string) {
	select {
	case s.pokeChan(name) <- struct{}{}:
	default:
	}
}

func (s *agentStore) pokeChan(name string) chan struct{} {
	s.pokeMu.Lock()
	defer s.pokeMu.Unlock()
	c, ok := s.pokes[name]
	if !ok {
		c = make(chan struct{}, 1)
		s.pokes[name] = c
	}
	return c
}

// stopNow asks the agent to stop its backup; false when none runs.
func (s *agentStore) stopNow(name string) bool {
	s.mu.Lock()
	running := s.running[name] != nil
	if running {
		s.stop[name] = true
	}
	s.mu.Unlock()
	if running {
		s.poke(name)
	}
	return running
}

// askFolder asks the agent for the subfolders of path.
func (s *agentStore) askFolder(name, path string) {
	s.mu.Lock()
	if s.listing[name] == nil {
		s.listing[name] = map[string]bool{}
	}
	s.listing[name][path] = true
	delete(s.folders[name], path)
	s.mu.Unlock()
	s.poke(name)
}

// folder is the agent's answer for path, once it came.
func (s *agentStore) folder(name, path string) (agentproto.Folder, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.folders[name][path]
	if ok {
		delete(s.folders[name], path)
	}
	return f, ok
}

// forget drops a question the agent did not answer in time.
func (s *agentStore) forget(name, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.listing[name], path)
}

func (s *agentStore) runNow(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.machines[name]
	if ok {
		rec.RunNow = true
		s.save()
	}
	if ok {
		s.poke(name)
	}
	return ok
}

func (s *agentStore) info() map[string]AgentInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]AgentInfo{}
	for name, rec := range s.machines {
		i := AgentInfo{Hostname: rec.Hostname, OS: rec.OS, Version: rec.Version, Paired: rec.Paired, Last: rec.Last,
			Settings: rec.Settings, RunNow: rec.RunNow, Running: s.running[name], Progress: s.progress[name],
			Features: s.features[name], Stopping: (s.stop[name] || s.stopping[name]) && s.running[name] != nil,
			Restore: s.restores[name], RestorePending: s.restoreReq[name], Syncs: s.syncs[name], VPN: s.vpn[name]}
		if i.Features == nil {
			i.Features = []string{}
		}
		if t, ok := s.seen[name]; ok {
			i.Seen = &t
		}
		out[name] = i
	}
	return out
}

// backupPage is the Backups page: the server and repositories from byonasd,
// the agents and open pairing codes from byonas-web.
type backupPage struct {
	backup.Status
	Agents   map[string]AgentInfo `json:"agents"`
	Pairings []PendingPairing     `json:"pairings"`
	// AgentVersion is the version of the agents byonas serves, Downloads
	// the builds; SelfSigned: fetching them needs curl -k (the agent pins
	// the certificate itself).
	AgentVersion string     `json:"agent_version"`
	Downloads    []Download `json:"downloads"`
	SelfSigned   bool       `json:"self_signed,omitempty"`
}

func (a *app) backup(w http.ResponseWriter, r *http.Request) {
	var st backup.Status
	if a.call(w, r, "backup.status", nil, &st) {
		agents := a.agents.info()
		for name, i := range agents {
			i.Outdated = agentproto.Newer(a.agentVersion, i.Version)
			agents[name] = i
		}
		host := hostOnly(r.Host)
		selfSigned := a.certFingerprint != nil && (a.passkeyHost == nil || !a.passkeyHost(host)) && a.certFingerprint(host) != ""
		writeJSON(w, http.StatusOK, backupPage{Status: st, Agents: agents, Pairings: a.agents.pending(), AgentVersion: a.agentVersion,
			Downloads: a.downloads(), SelfSigned: selfSigned})
	}
}

// Pairing is what the page shows to pair a machine: the code, how the
// agent reaches byonas-web and knows it is this NAS, and where to get it.
type Pairing struct {
	PendingPairing
	URL string `json:"url"`
	// Fingerprint is the SHA-256 of byonas-web's certificate, for an agent
	// that cannot check it otherwise (self-signed); "" when it can.
	Fingerprint string     `json:"fingerprint,omitempty"`
	Downloads   []Download `json:"downloads"`
}

// Download is a build of byonas-agent that byonas-web hands out.
type Download struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	File   string `json:"file"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

var agentFile = regexp.MustCompile(`^byonas-agent-(linux|windows|darwin)-(amd64|arm64)(\.exe)?$`)

// downloads lists the agents in the agent folder, with their checksums:
// the page shows them, so a download over a self-signed connection can be
// checked before it runs.
func (a *app) downloads() []Download {
	out := []Download{}
	if a.agentDir == "" {
		return out
	}
	entries, err := os.ReadDir(a.agentDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if d, ok := a.agentBuild(e.Name()); ok {
			out = append(out, d)
		}
	}
	return out
}

type hashedFile struct {
	Download
	mod time.Time
}

// agentBuild is an agent build in agentDir, with its sha256.
func (a *app) agentBuild(name string) (Download, bool) {
	m := agentFile.FindStringSubmatch(name)
	if m == nil || a.agentDir == "" {
		return Download{}, false
	}
	file := filepath.Join(a.agentDir, name)
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() {
		return Download{}, false
	}
	a.hashMu.Lock()
	defer a.hashMu.Unlock()
	if h, ok := a.agentHashes[name]; ok && h.Size == st.Size() && h.mod.Equal(st.ModTime()) {
		return h.Download, true
	}
	f, err := os.Open(file)
	if err != nil {
		return Download{}, false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return Download{}, false
	}
	d := Download{OS: m[1], Arch: m[2], File: name, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}
	if a.agentHashes == nil {
		a.agentHashes = map[string]hashedFile{}
	}
	a.agentHashes[name] = hashedFile{d, st.ModTime()}
	return d, true
}

// agentUpdate is the newer agent byonas has for the agent that checks in,
// nil when it has none or the agent cannot update itself.
func (a *app) agentUpdate(req agentproto.CheckinRequest) *agentproto.Update {
	if !slices.Contains(req.Features, agentproto.FeatureUpdate) || !agentproto.Newer(a.agentVersion, req.Version) {
		return nil
	}
	name := "byonas-agent-" + req.OS + "-" + req.Arch
	if req.OS == "windows" {
		name += ".exe"
	}
	d, ok := a.agentBuild(name)
	if !ok {
		return nil
	}
	return &agentproto.Update{Version: a.agentVersion, File: d.File, Size: d.Size, SHA256: d.SHA256}
}

// agentDownload serves an agent build. No session: it is the open source
// program, and the machine fetching it has no login on the NAS.
func (a *app) agentDownload(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	if a.agentDir == "" || !agentFile.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	http.ServeFile(w, r, filepath.Join(a.agentDir, name))
}

// backupPair makes a pairing code for a new machine.
func (a *app) backupPair(w http.ResponseWriter, r *http.Request) {
	var args backup.NameArgs
	if !readBody(w, r, &args) {
		return
	}
	if err := backup.CheckName(args.Name); err != nil {
		writeJSON(w, http.StatusBadRequest, apiError{Error: err.Error()})
		return
	}
	var st backup.Status
	if !a.call(w, r, "backup.status", nil, &st) {
		return
	}
	if !st.Byonas || !st.Running {
		writeJSON(w, http.StatusConflict, apiError{Error: "Set up backups first, and make sure restic-rest-server runs."})
		return
	}
	for _, m := range st.Machines {
		if m.Name == args.Name {
			writeJSON(w, http.StatusBadRequest, apiError{Error: "There is a machine " + args.Name + " already."})
			return
		}
	}
	p := Pairing{PendingPairing: a.agents.newPairing(args.Name), URL: "https://" + r.Host, Downloads: a.downloads()}
	host := hostOnly(r.Host)
	if a.certFingerprint != nil && (a.passkeyHost == nil || !a.passkeyHost(host)) {
		p.Fingerprint = a.certFingerprint(host)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, p)
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(hostport, "[]")
}

// backupRemove takes a machine away, its agent with it.
func (a *app) backupRemove(w http.ResponseWriter, r *http.Request) {
	var args backup.RemoveArgs
	if !readBody(w, r, &args) {
		return
	}
	args.Name = r.PathValue("name")
	// Its way in from outside first: that may not stay behind.
	if !a.call(w, r, "vpnserver.allow", wireguard.AllowArgs{Agent: args.Name}, nil) {
		return
	}
	if a.call(w, r, "backup.remove", args, nil) {
		a.agents.remove(args.Name)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (a *app) backupRunNow(w http.ResponseWriter, r *http.Request) {
	if !readBody(w, r, &struct{}{}) {
		return
	}
	if !a.agents.runNow(r.PathValue("name")) {
		writeJSON(w, http.StatusBadRequest, apiError{Error: r.PathValue("name") + " has no byonas agent."})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkSettings refuses settings the agent could not use: no folder, a
// folder or exclude restic would read as an option, or a schedule of less
// than an hour.
func checkSettings(s agentproto.Settings) string {
	if len(s.Paths) == 0 {
		return "Name at least one folder to back up."
	}
	if len(s.Paths) > 50 || len(s.Excludes) > 200 {
		return "That is more folders or excludes than byonas takes."
	}
	for _, list := range [][]string{s.Paths, s.Excludes} {
		for _, p := range list {
			if strings.TrimSpace(p) != p || p == "" || strings.HasPrefix(p, "-") || strings.ContainsAny(p, "\n\r\x00") || len(p) > 1024 {
				return "Not a folder or pattern: " + strconv.Quote(p)
			}
		}
	}
	if s.EveryHours < 1 || s.EveryHours > 24*31 {
		return "Back up every 1 to 744 hours."
	}
	if s.LimitUploadKiB < 0 {
		return "The upload limit cannot be negative."
	}
	return ""
}

// setSettings changes what a machine backs up; its agent gets them at the
// next check-in.
func (s *agentStore) setSettings(name string, set agentproto.Settings) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.machines[name]
	if ok {
		rec.Settings = set
		s.save()
		s.poke(name)
	}
	return ok
}

func (a *app) backupSettings(w http.ResponseWriter, r *http.Request) {
	var set agentproto.Settings
	if !readBody(w, r, &set) {
		return
	}
	if msg := checkSettings(set); msg != "" {
		writeJSON(w, http.StatusBadRequest, apiError{Error: msg})
		return
	}
	if !a.agents.setSettings(r.PathValue("name"), set) {
		writeJSON(w, http.StatusBadRequest, apiError{Error: r.PathValue("name") + " has no byonas agent."})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func newAgentToken() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// agentPair is the agent's first request: a valid code makes the machine's
// account and repository, and the agent its token.
func (a *app) agentPair(w http.ResponseWriter, r *http.Request) {
	addr := clientAddr(r)
	if wait := a.throttle.wait(addr); wait > 0 {
		writeJSON(w, http.StatusTooManyRequests, apiError{Error: "Too many wrong codes: try again in " + wait.Round(time.Second).String() + "."})
		return
	}
	var req agentproto.PairRequest
	if !readBody(w, r, &req) {
		return
	}
	name, ok := a.agents.takePairing(req.Code)
	if !ok {
		a.throttle.fail(addr)
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "This code is wrong or no longer valid: make a new one on the Backups page."})
		return
	}
	var added backup.Added
	if !a.call(w, r, "backup.add", backup.NameArgs{Name: name}, &added) {
		a.agents.putBack(req.Code, name)
		return
	}
	repo := agentproto.Repository{Host: hostOnly(r.Host), Port: added.Port, Path: added.Path, User: added.User,
		Password: added.Password, RepoPassword: added.RepoPassword, Certificate: added.Certificate}
	if added.Certificate == "" {
		// The server has the Let's Encrypt certificate: only its name
		// matches it.
		var cs certs.Status
		if err := a.daemon.Call(r.Context(), "certs.status", nil, &cs); err == nil && cs.Host != "" {
			repo.Host = cs.Host
		}
	}
	token := newAgentToken()
	settings := agentproto.DefaultSettings(req.OS)
	a.agents.add(name, &agentRecord{TokenHash: tokenKey(token), Hostname: req.Hostname, OS: req.OS, Version: req.Version,
		Paired: time.Now(), Settings: settings})
	a.throttle.reset(addr)
	a.log.Info("agent paired", "machine", name, "hostname", req.Hostname, "os", req.OS)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, agentproto.PairResponse{Name: name, Token: token, Repository: repo, Settings: settings})
}

// agentCheckin is the agent's minute: it says how it goes, byonas answers
// with its settings.
func (a *app) agentCheckin(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	name, ok := a.agents.byToken(token)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, apiError{Error: "This machine is not known to byonas (any more): pair it again."})
		return
	}
	var req agentproto.CheckinRequest
	if !readBody(w, r, &req) {
		return
	}
	resp, hold := a.agents.checkin(name, req)
	update := a.agentUpdate(req)
	if hold && update == nil {
		// Nothing for the agent now: hold the answer until there is, so
		// "Back up now", "Stop" and folders reach it within a second.
		wait := min(time.Duration(req.WaitSeconds)*time.Second, agentproto.MaxWait)
		t := time.NewTimer(wait)
		select {
		case <-a.agents.pokeChan(name):
		case <-t.C:
		case <-r.Context().Done():
		}
		t.Stop()
		resp = a.agents.answer(name)
	}
	if slices.Contains(req.Features, agentproto.FeatureSync) {
		resp.Syncs = a.syncsFor(r, name)
	}
	resp.Update = update
	resp.VPN = a.agentVPN(r.Context(), name, req)
	resp.TLS = a.agentTLS(r.Context(), hostOnly(r.Host))
	writeJSON(w, http.StatusOK, resp)
}

// backupStop stops the backup that runs on a machine.
func (a *app) backupStop(w http.ResponseWriter, r *http.Request) {
	if !readBody(w, r, &struct{}{}) {
		return
	}
	name := r.PathValue("name")
	info, ok := a.agents.info()[name]
	switch {
	case !ok:
		writeJSON(w, http.StatusBadRequest, apiError{Error: name + " has no byonas agent."})
	case !slices.Contains(info.Features, agentproto.FeatureStop):
		writeJSON(w, http.StatusConflict, apiError{Error: "The agent on " + name + " is too old to stop a backup: install the new one (see the Backups page)."})
	case !a.agents.stopNow(name):
		writeJSON(w, http.StatusConflict, apiError{Error: "No backup runs on " + name + "."})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// folderWait is how long the page waits for the agent to list a folder.
const folderWait = 15 * time.Second

// backupFolders asks the agent on a machine for the subfolders of a
// folder, for the tree to pick what to back up, and waits for its answer.
func (a *app) backupFolders(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if !readBody(w, r, &req) {
		return
	}
	name := r.PathValue("name")
	info, ok := a.agents.info()[name]
	switch {
	case !ok:
		writeJSON(w, http.StatusBadRequest, apiError{Error: name + " has no byonas agent."})
		return
	case !slices.Contains(info.Features, agentproto.FeatureBrowse):
		writeJSON(w, http.StatusConflict, apiError{Error: "The agent on " + name + " is too old to show its folders: install the new one."})
		return
	case info.Seen == nil || time.Since(*info.Seen) > 2*agentproto.MaxWait:
		writeJSON(w, http.StatusConflict, apiError{Error: name + " does not answer now: it is off, asleep or away from home."})
		return
	case len(req.Path) > 4096 || strings.ContainsAny(req.Path, "\x00\n"):
		writeJSON(w, http.StatusBadRequest, apiError{Error: "Not a folder."})
		return
	}
	a.agents.askFolder(name, req.Path)
	deadline := time.Now().Add(folderWait)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if f, ok := a.agents.folder(name, req.Path); ok {
			w.Header().Set("Cache-Control", "no-store")
			writeJSON(w, http.StatusOK, f)
			return
		}
		if time.Now().After(deadline) {
			a.agents.forget(name, req.Path)
			writeJSON(w, http.StatusGatewayTimeout, apiError{Error: name + " did not answer in time."})
			return
		}
		select {
		case <-tick.C:
		case <-r.Context().Done():
			a.agents.forget(name, req.Path)
			return
		}
	}
}

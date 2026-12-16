// Package agent is byonas-agent: it runs on a machine that backs up to the
// NAS. It pairs once with byonas-web, then keeps checking in: it gets its
// settings, says how its backups go, lists folders for the tree on the
// Backups page, and runs restic when a backup is due or byonas asks for
// one (and stops it when asked). restic sends the backup straight to the
// REST server on the NAS.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/version"
)

// Version is the version of byonas the agent came with.
var Version = version.Version

// RetryAfter is how long the agent waits after a failed backup.
const RetryAfter = time.Hour

// Config is what the agent keeps, in agent.json (mode 0600: it holds the
// passwords).
type Config struct {
	URL         string `json:"url"`
	Fingerprint string `json:"fingerprint,omitempty"`
	// KeyPin is the SHA-256 of the public key of byonas-web's self-signed
	// certificate: a renewed certificate keeps the key.
	KeyPin     string                `json:"key_pin,omitempty"`
	Name       string                `json:"name"`
	Token      string                `json:"token"`
	Repository agentproto.Repository `json:"repository"`
	Settings   agentproto.Settings   `json:"settings"`
	Last       *agentproto.Run       `json:"last,omitempty"`
	LastGood   time.Time             `json:"last_good"`
	// VPN is the way home from outside, nil on a machine that cannot.
	VPN *VPNConfig `json:"vpn,omitempty"`

	// way is the NAS's address in the VPN while that is on: byonas-web is
	// there then, whatever its name in URL leads to outside.
	way *atomic.Pointer[string]
}

// Dirs are where the agent keeps its files on this system.
type Dirs struct {
	Config string // agent.json, nas.pem
	Cache  string // restic's cache
	State  string // what folder sync keeps between rounds
	// Status is where the service writes status.json, for every user
	// on the machine to read; empty: nowhere.
	Status string
}

// SystemDirs are the folders of the agent as a system service.
func SystemDirs() Dirs {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return Dirs{Config: filepath.Join(base, "byonas-agent"), Cache: filepath.Join(base, "byonas-agent", "cache"),
			State: filepath.Join(base, "byonas-agent", "state"), Status: filepath.Join(base, "byonas-agent", "status")}
	case "darwin":
		return Dirs{Config: "/Library/Application Support/byonas-agent", Cache: "/Library/Caches/byonas-agent",
			State: "/Library/Application Support/byonas-agent/state", Status: "/var/run/byonas-agent"}
	default:
		return Dirs{Config: "/etc/byonas-agent", Cache: "/var/cache/byonas-agent", State: "/var/lib/byonas-agent",
			Status: "/run/byonas-agent"}
	}
}

func (d Dirs) file() string { return filepath.Join(d.Config, "agent.json") }
func (d Dirs) cert() string { return filepath.Join(d.Config, "nas.pem") }

// Load reads the agent's config.
func Load(d Dirs) (*Config, error) {
	b, err := os.ReadFile(d.file())
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("this machine is not paired yet: run byonas-agent install with the code from the Backups page")
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", d.file(), err)
	}
	return &c, nil
}

// Save writes the config, readable only by the agent's own account.
func (c *Config) Save(d Dirs) error {
	if err := os.MkdirAll(d.Config, 0o700); err != nil {
		return err
	}
	if err := secureDir(d.Config); err != nil {
		return fmt.Errorf("keeping others out of %s: %w", d.Config, err)
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := d.file() + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if c.Repository.Certificate != "" {
		if err := os.WriteFile(d.cert(), []byte(c.Repository.Certificate), 0o644); err != nil {
			return err
		}
	} else {
		os.Remove(d.cert())
	}
	return os.Rename(tmp, d.file())
}

// client talks to byonas-web at c.URL. With a fingerprint (a self-signed
// certificate, which cannot be checked otherwise) the certificate must be
// that one, or have the pinned key (a renewed one), or be one the system
// trusts for the name in the URL (Let's Encrypt came); without, it must be
// one the system trusts.
func client(c *Config) *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 15 * time.Second}
	dial := dialer.DialContext
	if u, err := url.Parse(c.URL); err == nil && c.way != nil {
		nas := hostPort(u)
		dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if ip := c.way.Load(); ip != nil && addr == nas {
				_, port, _ := net.SplitHostPort(addr)
				addr = net.JoinHostPort(*ip, port)
			}
			return dialer.DialContext(ctx, network, addr)
		}
	}
	// Long enough for a check-in byonas holds (agentproto.MaxWait).
	return &http.Client{Timeout: agentproto.MaxWait + 30*time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsConfig(c), Proxy: http.ProxyFromEnvironment, DialContext: dial}}
}

// tlsConfig is how the agent knows that it talks to byonas-web, see client.
func tlsConfig(c *Config) *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.Fingerprint != "" {
		cfg.InsecureSkipVerify = true
		host := ""
		if u, err := url.Parse(c.URL); err == nil && net.ParseIP(u.Hostname()) == nil {
			host = u.Hostname()
		}
		keyPin := c.KeyPin
		if keyPin == "" {
			keyPin = keyOf(c.Repository.Certificate, c.Fingerprint)
		}
		cfg.VerifyPeerCertificate = pinned(c.Fingerprint, keyPin, host)
	}
	return cfg
}

// pinned accepts the certificate with this SHA-256, one with the public
// key keyPin, and one the system trusts for host (unless "").
func pinned(fingerprint, keyPin, host string) func([][]byte, [][]*x509.Certificate) error {
	want := normalHex(fingerprint)
	return func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) == 0 {
			return errors.New("no certificate")
		}
		if hexSum(raw[0]) == want {
			return nil
		}
		leaf, err := x509.ParseCertificate(raw[0])
		if err != nil {
			return err
		}
		if keyPin != "" && hexSum(leaf.RawSubjectPublicKeyInfo) == normalHex(keyPin) {
			return nil
		}
		if host != "" {
			inter := x509.NewCertPool()
			for _, r := range raw[1:] {
				if c, err := x509.ParseCertificate(r); err == nil {
					inter.AddCert(c)
				}
			}
			if _, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: inter}); err == nil {
				return nil
			}
		}
		return fmt.Errorf("the NAS's certificate is not the one paired with (fingerprint %s): pair this machine again if the NAS got a new certificate", want[:min(16, len(want))])
	}
}

// keyOf is the key pin of the certificate in certPEM when that is the one
// with fingerprint: the backup server has byonas-web's self-signed
// certificate, so an agent that never heard of key pins knows the key
// all the same.
func keyOf(certPEM, fingerprint string) string {
	block, _ := pem.Decode([]byte(certPEM))
	if block == nil || hexSum(block.Bytes) != normalHex(fingerprint) {
		return ""
	}
	leaf, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return ""
	}
	return hexSum(leaf.RawSubjectPublicKeyInfo)
}

func hexSum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func normalHex(s string) string { return strings.ToLower(strings.ReplaceAll(s, ":", "")) }

func post(ctx context.Context, c *http.Client, url, token string, in, out any) error {
	return postLimit(ctx, c, url, token, in, out, 1<<20)
}

// postLimit is post with an answer of up to limit bytes.
func postLimit(ctx context.Context, c *http.Client, url, token string, in, out any, limit int64) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return httpError(resp, data)
	}
	return json.Unmarshal(data, out)
}

// httpError is byonas-web's refusal in resp, data its body.
func httpError(resp *http.Response, data []byte) error {
	var e struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if json.Unmarshal(data, &e) == nil && e.Error != "" {
		return &HTTPError{Status: resp.StatusCode, Message: e.Error, Code: e.Code}
	}
	return &HTTPError{Status: resp.StatusCode, Message: resp.Status}
}

// HTTPError is byonas-web saying no.
type HTTPError struct {
	Status  int
	Message string
	Code    string // for programs: foldersync.CodeChanged
}

func (e *HTTPError) Error() string { return e.Message }

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// Pair trades a code from the Backups page for this machine's config.
func Pair(ctx context.Context, url, code, fingerprint string) (*Config, error) {
	url = strings.TrimRight(url, "/")
	if !strings.HasPrefix(url, "https://") {
		return nil, errors.New("the address of byonas starts with https://")
	}
	var resp agentproto.PairResponse
	req := agentproto.PairRequest{Code: code, Hostname: hostname(), OS: runtime.GOOS, Version: Version}
	if err := post(ctx, client(&Config{URL: url, Fingerprint: fingerprint}), url+agentproto.PairPath, "", req, &resp); err != nil {
		return nil, fmt.Errorf("pairing with %s: %w", url, err)
	}
	return &Config{URL: url, Fingerprint: fingerprint, Name: resp.Name, Token: resp.Token, Repository: resp.Repository, Settings: resp.Settings}, nil
}

// Agent is the running agent.
type Agent struct {
	Dirs   Dirs
	Restic string
	Log    *slog.Logger

	mu       sync.Mutex
	cfg      *Config
	running  *time.Time
	progress *agentproto.Progress
	now      func() time.Time
	// wake cuts the loop's held check-in short when a backup or restore
	// begins or ends, so byonas hears of it at once.
	wake chan struct{}
	// stop ends the running backup; stopped is why, when it was stopped.
	stop    context.CancelFunc
	stopped string
	// asked: the person asked for the running backup.
	asked bool
	// restore is the restore that runs, or the last one.
	restore *agentproto.RestoreRun
	// syncs are the synced folders that run, by ID.
	syncs map[string]*syncRunner
	// updateFailed is the version an update to failed, at updateFailedAt.
	updateFailed   string
	updateFailedAt time.Time
	// For status.json: when the agent started, and how the check-ins
	// go (see reach).
	started     time.Time
	reached     *time.Time
	unreachable *time.Time
	reachErr    string
	unknown     bool
	// The VPN home, see vpn.go, and how it goes.
	vpn    *vpn
	vpnNow vpnSay
	// statusNow makes the service write status.json at once.
	statusNow chan struct{}
}

// Features are what this agent tells byonas it can do.
// Folder sync is for Linux machines in v1.
var Features = func() []string {
	f := []string{agentproto.FeatureWait, agentproto.FeatureBrowse, agentproto.FeatureStop, agentproto.FeatureRestore, agentproto.FeatureUpdate}
	if runtime.GOOS == "linux" {
		f = append(f, agentproto.FeatureSync)
	}
	return f
}()

// New returns an agent for the config in d.
func New(log *slog.Logger, d Dirs, restic string) (*Agent, error) {
	cfg, err := Load(d)
	if err != nil {
		return nil, err
	}
	cfg.way = &atomic.Pointer[string]{}
	return &Agent{Dirs: d, Restic: restic, Log: log, cfg: cfg, now: time.Now, wake: make(chan struct{}, 1), started: time.Now(),
		vpn: newVPN(d), statusNow: make(chan struct{}, 1)}, nil
}

// wakeUp cuts a held check-in short.
func (a *Agent) wakeUp() {
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// due says whether a backup should start.
func due(now time.Time, s agentproto.Settings, lastGood time.Time, last *agentproto.Run) bool {
	return !now.Before(nextBackup(s, lastGood, last))
}

// nextBackup is when a backup should start: at once (the zero time) when
// there is none yet, else when the last good one is EveryHours old, but not
// within RetryAfter of a failed one, nor within EveryHours of one byonas
// stopped ("Back up now" still starts one). One that stopped because the
// machine left home goes on as soon as it is back.
func nextBackup(s agentproto.Settings, lastGood time.Time, last *agentproto.Run) time.Time {
	every := time.Duration(max(s.EveryHours, 1)) * time.Hour
	var next time.Time
	if !lastGood.IsZero() {
		next = lastGood.Add(every)
	}
	if last == nil || last.OK && !last.Stopped || last.Stopped && last.Error == LeftHome {
		return next
	}
	wait := RetryAfter
	if last.Stopped {
		wait = every
	}
	if t := last.End.Add(wait); t.After(next) {
		next = t
	}
	return next
}

// Run checks in until ctx ends, or until the agent updated itself
// (ErrRestart), and starts a backup when one is due or
// byonas asks for it. byonas holds a check-in until it has something for
// the agent (at most agentproto.MaxWait), so the agent checks in again at
// once and hears of "Back up now", "Stop" or a folder to list within a
// second; with an older byonas it checks in every minute. Without
// byonas-web (a laptop away from home) nothing starts: the backup could not
// reach the NAS either.
func (a *Agent) Run(ctx context.Context) error {
	// status.json goes when the service stops, not when it restarts as
	// a new version: that one writes it again.
	sctx, stopStatus := context.WithCancel(ctx)
	statusDone := make(chan struct{})
	go func() {
		a.statusLoop(sctx)
		close(statusDone)
	}()
	defer func() {
		stopStatus()
		<-statusDone
		if ctx.Err() != nil && a.Dirs.Status != "" {
			os.Remove(StatusFile(a.Dirs))
		}
	}()
	vctx, stopVPN := context.WithCancel(ctx)
	vpnDone := make(chan struct{})
	go func() {
		a.vpnLoop(vctx)
		close(vpnDone)
	}()
	defer func() {
		stopVPN()
		<-vpnDone
	}()
	go a.controlLoop(vctx)
	done := make(chan struct{}, 1)
	var folders []agentproto.Folder
	pause := time.Duration(0)
	// fresh: the agent may have missed something, so byonas must not hold
	// this check-in until there is news.
	fresh := true
	for {
		if pause > 0 {
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(pause):
			case <-done:
			case <-a.wake:
			}
		}
		if ctx.Err() != nil {
			return nil
		}
		a.mu.Lock()
		running := a.running != nil || (a.restore != nil && a.restore.End == nil)
		a.mu.Unlock()
		wait := agentproto.MaxWait
		if running {
			// Progress goes along with each check-in.
			wait = agentproto.ProgressEvery
		}
		if fresh {
			wait = 0
		}
		// A backup or restore that starts or ends cuts a held check-in
		// short, so byonas hears of it at once.
		cctx, cancel := context.WithCancel(ctx)
		exited := make(chan struct{})
		woken := false
		go func() {
			defer close(exited)
			select {
			case <-done:
				woken = true
				cancel()
			case <-a.wake:
				woken = true
				cancel()
			case <-cctx.Done():
			}
		}()
		resp, err := a.checkin(cctx, int(wait/time.Second), folders)
		cancel()
		<-exited
		fresh = err != nil
		if woken && err != nil {
			pause = 0
			continue
		}
		var he *HTTPError
		switch {
		case errors.As(err, &he) && he.Status == http.StatusUnauthorized:
			a.mu.Lock()
			a.reach(err, true)
			a.takeVPN(&agentproto.VPN{})
			a.mu.Unlock()
			a.Log.Error("byonas does not know this machine (any more)", "err", err)
			pause = 10 * time.Minute
			continue
		case err != nil:
			if ctx.Err() != nil {
				return nil
			}
			a.mu.Lock()
			a.reach(err, false)
			a.mu.Unlock()
			a.Log.Warn("cannot reach byonas", "err", err)
			pause = agentproto.CheckinEvery
			continue
		}
		a.mu.Lock()
		a.reach(nil, false)
		a.mu.Unlock()
		folders = nil
		a.mu.Lock()
		update := a.canUpdate(resp.Update)
		a.mu.Unlock()
		if update {
			a.Log.Info("updating the agent", "from", Version, "to", resp.Update.Version)
			if err := a.update(ctx, *resp.Update); err != nil {
				a.Log.Error("cannot update the agent", "to", resp.Update.Version, "err", err)
				a.mu.Lock()
				a.updateFailed, a.updateFailedAt = resp.Update.Version, a.now()
				a.mu.Unlock()
			} else {
				a.stopSyncs()
				a.Log.Info("the new agent is in place: restarting", "version", resp.Update.Version)
				return ErrRestart
			}
		}
		if resp.Stop {
			a.Stop()
		}
		if resp.Syncs != nil {
			a.reconcileSyncs(ctx, resp.Syncs)
		}
		a.mu.Lock()
		start := a.running == nil && (resp.RunNow || !a.backupWaits() && due(a.now(), a.cfg.Settings, a.cfg.LastGood, a.cfg.Last))
		if start {
			a.asked = resp.RunNow
		}
		restore := resp.Restore != nil && (a.restore == nil || (a.restore.End != nil && a.restore.ID != resp.Restore.ID))
		a.mu.Unlock()
		if restore {
			go a.Restore(ctx, *resp.Restore)
		}
		if start {
			go func() {
				a.Backup(ctx)
				done <- struct{}{}
			}()
		}
		if len(resp.List) > 0 {
			folders = listFolders(resp.List)
		}
		switch {
		case resp.Wait || len(folders) > 0 || woken:
			pause = 0
		case running:
			pause = agentproto.ProgressEvery
		default:
			pause = agentproto.CheckinEvery
		}
	}
}

// LeftHome is why a backup stopped when the machine went outside.
const LeftHome = "this machine left home"

// Stop ends the running backup, if one runs, as byonas asks.
func (a *Agent) Stop() { a.stopBackup("stopped from byonas") }

func (a *Agent) stopBackup(why string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil && a.stopped == "" {
		a.Log.Info("stopping the backup", "why", why)
		a.stopped = why
		a.stop()
	}
}

// backupWaits: the machine is connected over the VPN, and backups wait until
// it is home: what is on the way may be slow, or paid by the gigabyte.
// a.mu is held.
func (a *Agent) backupWaits() bool { return a.vpnNow.on != nil && !a.cfg.Settings.OverVPN }

func (a *Agent) checkin(ctx context.Context, waitSeconds int, folders []agentproto.Folder) (agentproto.CheckinResponse, error) {
	a.mu.Lock()
	req := agentproto.CheckinRequest{Hostname: hostname(), OS: runtime.GOOS, Arch: runtime.GOARCH, Version: Version, Running: a.running, Progress: a.progress, Last: a.cfg.Last,
		Features: Features, WaitSeconds: waitSeconds, Folders: folders}
	if a.restore != nil {
		r := *a.restore
		req.Restore = &r
	}
	req.Syncs = a.syncStates()
	if req.VPN = a.vpnState(); req.VPN != nil {
		req.Features = append(slices.Clone(Features), agentproto.FeatureVPN)
	}
	cfg := *a.cfg
	a.mu.Unlock()
	var resp agentproto.CheckinResponse
	if err := post(ctx, client(&cfg), cfg.URL+agentproto.CheckinPath, cfg.Token, req, &resp); err != nil {
		return resp, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !settingsEqual(a.cfg.Settings, resp.Settings) {
		a.cfg.Settings = resp.Settings
		if err := a.cfg.Save(a.Dirs); err != nil {
			a.Log.Warn("cannot save the settings", "err", err)
		}
		a.Log.Info("new settings from byonas", "paths", resp.Settings.Paths, "every_hours", resp.Settings.EveryHours)
	}
	if changed := a.cfg.applyTLS(resp.TLS); changed != "" {
		if err := a.cfg.Save(a.Dirs); err != nil {
			a.Log.Warn("cannot save what byonas says about its certificates", "err", err)
		}
		a.Log.Info("took over what byonas says about its certificates", "for", changed)
	}
	a.takeVPN(resp.VPN)
	return resp, nil
}

// applyTLS takes what byonas says about its certificates: what changed,
// "" for nothing.
func (c *Config) applyTLS(t *agentproto.TLS) string {
	if t == nil {
		return ""
	}
	var changed []string
	if t.Fingerprint != c.Fingerprint || t.KeyPin != c.KeyPin {
		// "": byonas-web has a certificate the system trusts for the
		// name the agent uses.
		c.Fingerprint, c.KeyPin = t.Fingerprint, t.KeyPin
		changed = append(changed, "byonas")
	}
	if r := t.Repo; r != nil {
		switch {
		case r.Certificate != "" && r.Certificate != c.Repository.Certificate:
			c.Repository.Certificate = r.Certificate
			changed = append(changed, "backup server")
		case r.Certificate == "" && r.Host != "" && (c.Repository.Certificate != "" || c.Repository.Host != r.Host):
			// Let's Encrypt, for the name restic has to use now.
			c.Repository.Certificate, c.Repository.Host = "", r.Host
			changed = append(changed, "backup server, now "+r.Host)
		}
	}
	return strings.Join(changed, ", ")
}

func settingsEqual(a, b agentproto.Settings) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// backupArgs is restic's command line for the settings.
func backupArgs(s agentproto.Settings) []string {
	args := []string{"backup", "--json", "--exclude-caches", "--exclude-if-present", ".nobackup"}
	for _, e := range s.Excludes {
		args = append(args, "--exclude", e)
	}
	if s.LimitUploadKiB > 0 {
		args = append(args, "--limit-upload", strconv.Itoa(s.LimitUploadKiB))
	}
	if runtime.GOOS == "windows" {
		// Volume shadow copies: files in use are read as they were.
		args = append(args, "--use-fs-snapshot")
	}
	return append(append(args, "--"), s.Paths...)
}

// output follows restic backup --json as it runs: each status line is the
// progress, the summary line at the end says what the backup did, and
// error lines are files it could not read.
type output struct {
	run      agentproto.Run
	errs     int
	progress func(agentproto.Progress)
}

func (o *output) line(b []byte) {
	var line struct {
		MessageType string `json:"message_type"`
		// status
		PercentDone      float64  `json:"percent_done"`
		FilesDone        int      `json:"files_done"`
		TotalFiles       int      `json:"total_files"`
		BytesDone        int64    `json:"bytes_done"`
		TotalBytes       int64    `json:"total_bytes"`
		SecondsElapsed   int      `json:"seconds_elapsed"`
		SecondsRemaining int      `json:"seconds_remaining"`
		ErrorCount       int      `json:"error_count"`
		CurrentFiles     []string `json:"current_files"`
		// summary
		FilesNew     int    `json:"files_new"`
		FilesChanged int    `json:"files_changed"`
		DataAdded    int64  `json:"data_added"`
		SnapshotID   string `json:"snapshot_id"`
	}
	if json.Unmarshal(b, &line) != nil {
		return
	}
	switch line.MessageType {
	case "status":
		if o.progress != nil {
			o.progress(agentproto.Progress{Percent: line.PercentDone * 100, FilesDone: line.FilesDone, TotalFiles: line.TotalFiles,
				BytesDone: line.BytesDone, TotalBytes: line.TotalBytes, SecondsElapsed: line.SecondsElapsed,
				SecondsRemaining: line.SecondsRemaining, ErrorCount: line.ErrorCount, CurrentFiles: line.CurrentFiles})
		}
	case "summary":
		o.run.FilesNew, o.run.FilesChanged, o.run.DataAdded, o.run.Snapshot = line.FilesNew, line.FilesChanged, line.DataAdded, line.SnapshotID
	case "error":
		o.errs++
	}
}

// read follows r to its end.
func (o *output) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		o.line(sc.Bytes())
	}
	io.Copy(io.Discard, r) // a line past the buffer: keep restic from blocking
}

// summary reads a whole restic backup --json at once.
func summary(out []byte) (agentproto.Run, int) {
	var o output
	o.read(bytes.NewReader(out))
	return o.run, o.errs
}

// Backup runs one backup now and keeps how it went.
func (a *Agent) Backup(ctx context.Context) agentproto.Run {
	a.mu.Lock()
	start := a.now()
	a.running = &start
	a.progress = &agentproto.Progress{}
	cfg := *a.cfg
	bctx, stop := context.WithCancel(ctx)
	defer stop()
	a.stop, a.stopped = stop, ""
	a.mu.Unlock()
	a.wakeUp()

	a.Log.Info("backup started", "paths", cfg.Settings.Paths)
	cmd := exec.CommandContext(bctx, a.Restic, backupArgs(cfg.Settings)...)
	// Stopped: restic gets an interrupt, so it removes its lock in the
	// repository; what it already sent is used by the next backup.
	cmd.Cancel = func() error {
		if runtime.GOOS == "windows" {
			return cmd.Process.Kill()
		}
		return cmd.Process.Signal(os.Interrupt)
	}
	cmd.WaitDelay = 30 * time.Second
	cmd.Env = append(os.Environ(),
		"RESTIC_REPOSITORY="+cfg.Repository.URL(),
		"RESTIC_PASSWORD="+cfg.Repository.RepoPassword,
		"RESTIC_CACHE_DIR="+a.Dirs.Cache,
		"RESTIC_PROGRESS_FPS=1",
	)
	if cfg.Repository.Certificate != "" {
		cmd.Env = append(cmd.Env, "RESTIC_CACERT="+a.Dirs.cert())
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	o := &output{progress: func(p agentproto.Progress) {
		a.mu.Lock()
		a.progress = &p
		a.mu.Unlock()
	}}
	stdout, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		o.read(stdout)
		err = cmd.Wait()
	}
	run, fileErrors := o.run, o.errs
	run.Start, run.End = start, a.now()
	var exit *exec.ExitError
	a.mu.Lock()
	stopped := a.stopped
	a.mu.Unlock()
	switch {
	case stopped != "":
		run.Stopped = true
		run.Error = stopped
	case err == nil:
		run.OK = true
	case errors.As(err, &exit) && exit.ExitCode() == 3 && run.Snapshot != "":
		// restic: the snapshot is made, but some files could not be read.
		run.OK = true
		run.Error = fmt.Sprintf("%d files or folders could not be read", fileErrors)
	default:
		run.Error = lastLine(errOut.String(), err)
	}
	a.mu.Lock()
	a.running, a.progress = nil, nil
	a.stop, a.stopped = nil, ""
	a.cfg.Last = &run
	if run.OK {
		a.cfg.LastGood = run.End
	}
	if err := a.cfg.Save(a.Dirs); err != nil {
		a.Log.Warn("cannot save how the backup went", "err", err)
	}
	a.mu.Unlock()
	a.Log.Info("backup done", "ok", run.OK, "error", run.Error, "snapshot", run.Snapshot,
		"files_new", run.FilesNew, "files_changed", run.FilesChanged, "data_added", run.DataAdded)
	return run
}

// lastLine is the last thing restic said on stderr, else the error,
// without the terminal codes restic writes to clear its progress line.
func lastLine(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(terminalCodes.ReplaceAllString(stderr, "")), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			// With --json, restic says why it ended as JSON too.
			var m struct {
				Message string `json:"message"`
			}
			if strings.HasPrefix(l, "{") && json.Unmarshal([]byte(l), &m) == nil && m.Message != "" {
				return m.Message
			}
			return l
		}
	}
	return err.Error()
}

var terminalCodes = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

// FindRestic is the restic to use: one next to byonas-agent first, else the
// system's.
func FindRestic() (string, error) {
	name := "restic"
	if runtime.GOOS == "windows" {
		name = "restic.exe"
	}
	if self, err := os.Executable(); err == nil {
		if p := filepath.Join(filepath.Dir(self), name); fileExists(p) {
			return p, nil
		}
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return "", errors.New("restic is not installed: on Debian or Ubuntu, apt install restic")
	}
	return p, nil
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

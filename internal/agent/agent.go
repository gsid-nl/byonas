// Package agent is byonas-agent: it runs on a machine that backs up to the
// NAS. It pairs once with byonas-web, then checks in every minute: it gets
// its settings, says how its backups go, and runs restic when a backup is
// due or byonas asks for one. restic sends the backup straight to the REST
// server on the NAS.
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
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// Version is set at build time.
var Version = "dev"

// RetryAfter is how long the agent waits after a failed backup.
const RetryAfter = time.Hour

// Config is what the agent keeps, in agent.json (mode 0600: it holds the
// passwords).
type Config struct {
	URL         string                `json:"url"`
	Fingerprint string                `json:"fingerprint,omitempty"`
	Name        string                `json:"name"`
	Token       string                `json:"token"`
	Repository  agentproto.Repository `json:"repository"`
	Settings    agentproto.Settings   `json:"settings"`
	Last        *agentproto.Run       `json:"last,omitempty"`
	LastGood    time.Time             `json:"last_good"`
}

// Dirs are where the agent keeps its files on this system.
type Dirs struct {
	Config string // agent.json, nas.pem
	Cache  string // restic's cache
}

// SystemDirs are the folders of the agent as a system service.
func SystemDirs() Dirs {
	switch runtime.GOOS {
	case "windows":
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		return Dirs{Config: filepath.Join(base, "byonas-agent"), Cache: filepath.Join(base, "byonas-agent", "cache")}
	case "darwin":
		return Dirs{Config: "/Library/Application Support/byonas-agent", Cache: "/Library/Caches/byonas-agent"}
	default:
		return Dirs{Config: "/etc/byonas-agent", Cache: "/var/cache/byonas-agent"}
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
	}
	return os.Rename(tmp, d.file())
}

// client talks to byonas-web. With a fingerprint, the certificate must be
// exactly that one (a self-signed certificate cannot be checked otherwise);
// without, it must be one the system trusts.
func client(fingerprint string) *http.Client {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if fingerprint != "" {
		cfg.InsecureSkipVerify = true
		cfg.VerifyPeerCertificate = pinned(fingerprint)
	}
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg, Proxy: http.ProxyFromEnvironment}}
}

// pinned accepts only the certificate with this SHA-256.
func pinned(fingerprint string) func([][]byte, [][]*x509.Certificate) error {
	want := strings.ToLower(strings.ReplaceAll(fingerprint, ":", ""))
	return func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) == 0 {
			return errors.New("no certificate")
		}
		sum := sha256.Sum256(raw[0])
		if hex.EncodeToString(sum[:]) != want {
			return fmt.Errorf("the NAS's certificate is not the one paired with (fingerprint %s): pair this machine again if the NAS got a new certificate", want[:16])
		}
		return nil
	}
}

func post(ctx context.Context, c *http.Client, url, token string, in, out any) error {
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
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			return &HTTPError{Status: resp.StatusCode, Message: e.Error}
		}
		return &HTTPError{Status: resp.StatusCode, Message: resp.Status}
	}
	return json.Unmarshal(data, out)
}

// HTTPError is byonas-web saying no.
type HTTPError struct {
	Status  int
	Message string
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
	if err := post(ctx, client(fingerprint), url+agentproto.PairPath, "", req, &resp); err != nil {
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
	// started wakes the loop when a backup begins, so byonas hears of it
	// at once.
	started chan struct{}
}

// New returns an agent for the config in d.
func New(log *slog.Logger, d Dirs, restic string) (*Agent, error) {
	cfg, err := Load(d)
	if err != nil {
		return nil, err
	}
	return &Agent{Dirs: d, Restic: restic, Log: log, cfg: cfg, now: time.Now, started: make(chan struct{}, 1)}, nil
}

// due says whether a backup should start: none yet, the last good one is
// EveryHours old, but not within RetryAfter of a failed one.
func due(now time.Time, s agentproto.Settings, lastGood time.Time, last *agentproto.Run) bool {
	if last != nil && !last.OK && now.Sub(last.End) < RetryAfter {
		return false
	}
	every := time.Duration(max(s.EveryHours, 1)) * time.Hour
	return lastGood.IsZero() || now.Sub(lastGood) >= every
}

// Run checks in every minute until ctx ends, and starts a backup when one
// is due or byonas asks for it. Without byonas-web (a laptop away from
// home) nothing starts: the backup could not reach the NAS either.
func (a *Agent) Run(ctx context.Context) error {
	done := make(chan struct{}, 1)
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case <-done:
		case <-a.started:
		}
		runNow, err := a.checkin(ctx)
		var he *HTTPError
		switch {
		case errors.As(err, &he) && he.Status == http.StatusUnauthorized:
			a.Log.Error("byonas does not know this machine (any more)", "err", err)
			t.Reset(10 * time.Minute)
			continue
		case err != nil:
			a.Log.Warn("cannot reach byonas", "err", err)
		default:
			a.mu.Lock()
			start := a.running == nil && (runNow || due(a.now(), a.cfg.Settings, a.cfg.LastGood, a.cfg.Last))
			a.mu.Unlock()
			if start {
				go func() {
					a.Backup(ctx)
					done <- struct{}{}
				}()
			}
		}
		a.mu.Lock()
		every := agentproto.CheckinEvery
		if a.running != nil {
			every = agentproto.ProgressEvery
		}
		a.mu.Unlock()
		t.Reset(every)
	}
}

func (a *Agent) checkin(ctx context.Context) (bool, error) {
	a.mu.Lock()
	req := agentproto.CheckinRequest{Hostname: hostname(), OS: runtime.GOOS, Version: Version, Running: a.running, Progress: a.progress, Last: a.cfg.Last}
	url, token, fp := a.cfg.URL, a.cfg.Token, a.cfg.Fingerprint
	a.mu.Unlock()
	var resp agentproto.CheckinResponse
	if err := post(ctx, client(fp), url+agentproto.CheckinPath, token, req, &resp); err != nil {
		return false, err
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
	return resp.RunNow, nil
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
	a.mu.Unlock()
	select {
	case a.started <- struct{}{}:
	default:
	}

	a.Log.Info("backup started", "paths", cfg.Settings.Paths)
	cmd := exec.CommandContext(ctx, a.Restic, backupArgs(cfg.Settings)...)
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
	switch {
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

// lastLine is the last thing restic said on stderr, else the error.
func lastLine(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return err.Error()
}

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

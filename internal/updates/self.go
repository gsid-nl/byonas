package updates

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/version"
	"github.com/gsid-nl/byonas/packaging"
)

// byonas's own updates: the releases on GitHub. SHA256SUMS of a release says
// which version it is and what its files are, and is signed with the release
// key, whose public half is built into this byonas. Nothing of a release
// counts before that signature is good, so whoever can change the files at
// GitHub still cannot offer a NAS another byonas.

const (
	sumsFile = "SHA256SUMS"
	// maxSums and maxDeb bound what is downloaded; a package is 16 MB now.
	maxSums = 64 << 10
	maxDeb  = 200 << 20
	// checkTimeout is below the time a page waits for an answer.
	checkTimeout = 20 * time.Second
)

// SelfStatus is what byonas.status returns.
type SelfStatus struct {
	Version string `json:"version"`           // the byonas that runs
	Newest  string `json:"newest,omitempty"`  // a newer release, when there is one
	Notes   string `json:"notes,omitempty"`   // the page that says what is new in it
	Checked int64  `json:"checked,omitempty"` // the last look that worked, unix time
	Error   string `json:"error,omitempty"`   // why the last look did not
	Auto    bool   `json:"auto"`              // it looks every day
}

// Self finds new releases of byonas and installs them.
type Self struct {
	Releases   string // the releases page
	ConfigFile string
	// Dir is where a package waits for apt, and holds nothing else: Fetch
	// empties it. It is root's, unlike /var/lib/byonas, so nothing can
	// change the package after the check.
	Dir           string
	Version, Arch string
	Key           []byte
	Apt           *Manager // runs apt, one job at a time
	Log           *slog.Logger

	mu      sync.Mutex
	newest  string
	checked int64
	problem string
}

// NewSelf returns the Self of this machine.
func NewSelf(log *slog.Logger, apt *Manager) *Self {
	return &Self{
		Releases:   "https://github.com/gsid-nl/byonas/releases",
		ConfigFile: "/etc/byonas/updates.json",
		Dir:        "/var/cache/byonas-update",
		Version:    version.Version,
		Arch:       runtime.GOARCH,
		Key:        packaging.ReleaseKey,
		Apt:        apt,
		Log:        log,
	}
}

// selfConfig is ConfigFile; without the file byonas looks every day.
type selfConfig struct {
	Check bool `json:"check"`
}

func (s *Self) auto() bool {
	cfg := selfConfig{Check: true}
	b, err := os.ReadFile(s.ConfigFile)
	if err != nil {
		return true
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		s.Log.Warn("reading "+s.ConfigFile, "err", err)
	}
	return cfg.Check
}

// SetAuto switches the daily look on or off.
func (s *Self) SetAuto(on bool) error {
	b, err := json.Marshal(selfConfig{Check: on})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.ConfigFile), 0o755); err != nil {
		return err
	}
	tmp := s.ConfigFile + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.ConfigFile)
}

// Status says what the last look found.
func (s *Self) Status() SelfStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := SelfStatus{Version: s.Version, Newest: s.newest, Checked: s.checked, Error: s.problem, Auto: s.auto()}
	if st.Newest != "" {
		st.Notes = s.Releases + "/tag/" + st.Newest
	}
	return st
}

// Run looks for a new release every day, unless that is switched off; the
// first time a few minutes after byonasd starts.
func (s *Self) Run(ctx context.Context) {
	t := time.NewTimer(3 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		next := 24 * time.Hour
		if s.auto() {
			if err := s.Check(ctx); err != nil {
				s.Log.Warn("looking for a new byonas", "err", err)
				next = 3 * time.Hour
			}
		}
		t.Reset(next)
	}
}

// Check looks which release is the newest.
func (s *Self) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	found := ""
	sums, err := s.sums(ctx, s.Releases+"/latest/download")
	if err == nil {
		for name := range sums {
			if m := debName.FindStringSubmatch(name); m != nil && m[2] == s.Arch {
				found = m[1]
			}
		}
		if found == "" {
			err = fmt.Errorf("the newest release has no package for %s", s.Arch)
		}
	}
	newer := err == nil && s.newer(ctx, found)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.problem = err.Error()
		return err
	}
	s.problem, s.newest, s.checked = "", "", time.Now().Unix()
	if newer {
		s.newest = found
	}
	return nil
}

var (
	releaseName = regexp.MustCompile(`^\d+(?:\.\d+){1,3}$`)
	debName     = regexp.MustCompile(`^byonas_(\d+(?:\.\d+){1,3})_([a-z0-9]+)\.deb$`)
	sumLine     = regexp.MustCompile(`^([0-9a-f]{64})  ([A-Za-z0-9._-]+)$`)
)

func (s *Self) deb(v string) string { return "byonas_" + v + "_" + s.Arch + ".deb" }

// newer says whether release v is newer than this byonas. A build without a
// version (go run) is never updated.
func (s *Self) newer(ctx context.Context, v string) bool {
	if s.Version == "" || s.Version[0] < '0' || s.Version[0] > '9' {
		return false
	}
	_, err := s.Apt.run(ctx, "dpkg", "--compare-versions", v, "gt", s.Version)
	return err == nil
}

// sums returns the checksums of the release at base, by file name, once its
// signature is good.
func (s *Self) sums(ctx context.Context, base string) (map[string]string, error) {
	dir, err := os.MkdirTemp("", "byonas-release-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file, sig, key := filepath.Join(dir, sumsFile), filepath.Join(dir, sumsFile+".asc"), filepath.Join(dir, "key.asc")
	if err := os.WriteFile(key, s.Key, 0o600); err != nil {
		return nil, err
	}
	for _, f := range []string{file, sig} {
		if _, err := fetch(ctx, base+"/"+filepath.Base(f), f, maxSums); err != nil {
			return nil, err
		}
	}
	// sqv is what apt checks Debian's own signatures with.
	if _, err := s.Apt.run(ctx, "sqv", "--keyring", key, sig, file); err != nil {
		return nil, fmt.Errorf("the release is not signed with the byonas release key: %v", err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	for l := range strings.Lines(string(b)) {
		if m := sumLine.FindStringSubmatch(strings.TrimRight(l, "\n")); m != nil {
			sums[m[2]] = m[1]
		}
	}
	return sums, nil
}

// fetch downloads url to file and returns its SHA-256.
func fetch(ctx context.Context, url, file string, limit int64) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "byonas")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", url, resp.Status)
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return "", fmt.Errorf("%s: %w", url, err)
	}
	if n > limit {
		return "", fmt.Errorf("%s is larger than %d bytes", url, limit)
	}
	return hex.EncodeToString(h.Sum(nil)), f.Close()
}

// Fetch downloads the package of release v into Dir, checks it, and returns
// its path. byonasd -fetch-update runs it, in the unit that then runs apt.
func (s *Self) Fetch(ctx context.Context, v string) (string, error) {
	if !releaseName.MatchString(v) {
		return "", fmt.Errorf("%q is not a release", v)
	}
	if !s.newer(ctx, v) {
		return "", fmt.Errorf("byonas %s is not newer than %s", v, s.Version)
	}
	base, name := s.Releases+"/download/"+v, s.deb(v)
	sums, err := s.sums(ctx, base)
	if err != nil {
		return "", err
	}
	want, ok := sums[name]
	if !ok {
		return "", fmt.Errorf("release %s has no %s", v, name)
	}
	// What an update that failed left behind.
	if err := os.RemoveAll(s.Dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", err
	}
	file := filepath.Join(s.Dir, name)
	got, err := fetch(ctx, base+"/"+name, file+".part", maxDeb)
	if err == nil && got != want {
		err = errors.New(name + " does not match its checksum")
	}
	if err != nil {
		os.Remove(file + ".part")
		return "", err
	}
	return file, os.Rename(file+".part", file)
}

// Update installs release v, the one the page offered, in byonas-apt.service:
// apt restarts byonasd and byonas-web half way. --no-remove: an update never
// takes another package away.
func (s *Self) Update(ctx context.Context, v string) error {
	if st := s.Status(); v == "" || v != st.Newest {
		return rpc.BadRequest("byonas %s is not the newest release: look for updates again", v)
	}
	file := filepath.Join(s.Dir, s.deb(v))
	s.Apt.mu.Lock()
	defer s.Apt.mu.Unlock()
	// The package lists only matter when the new byonas needs a package
	// more: a repository that does not answer does not stop the update.
	return s.Apt.start(ctx, "byonas:"+v, fmt.Sprintf(
		"byonasd -fetch-update %s && { apt-get update; apt-get %s --no-remove install %s && rm -f %s; }", v, upgradeOpts, file, file))
}

// SelfArgs are the arguments of byonas.update.
type SelfArgs struct {
	Version string `json:"version"`
}

// HandleStatus is byonas.status.
func (s *Self) HandleStatus(_ context.Context, raw json.RawMessage) (any, error) {
	if err := none(raw); err != nil {
		return nil, err
	}
	return s.Status(), nil
}

// HandleCheck is byonas.check. What went wrong is in the status.
func (s *Self) HandleCheck(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := none(raw); err != nil {
		return nil, err
	}
	if err := s.Check(ctx); err != nil {
		s.Log.Warn("looking for a new byonas", "err", err)
	}
	return struct{}{}, nil
}

// HandleAuto is byonas.auto.
func (s *Self) HandleAuto(_ context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[AutoArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, s.SetAuto(a.Enabled)
}

// HandleUpdate is byonas.update: it starts the update and returns.
func (s *Self) HandleUpdate(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SelfArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, s.Update(ctx, a.Version)
}

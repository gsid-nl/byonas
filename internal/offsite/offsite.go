// Package offsite keeps a copy of the NAS itself somewhere else: restic
// backs up the chosen datasets, each from a ZFS snapshot so the copy is
// consistent, to an SFTP server (such as a Hetzner Storage Box) or to a
// cloud account of the cloud sync page, through rclone.
//
// The copy is encrypted with a password byonas makes and keeps on the NAS;
// the recovery sheet gives it to the person, because a copy that only the
// lost NAS could open is no copy. byonasd -offsite-run makes one copy; the
// timer byonas-offsite.timer runs it every day at the time set here.
package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/statedir"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Kinds of target.
const (
	SFTP    = "sftp"
	Account = "account"
)

// Unit is the systemd service that makes a copy; its timer has the same name.
const Unit = "byonas-offsite"

// SnapshotName is the ZFS snapshot a run backs up from, of every dataset.
const SnapshotName = "byonas-offsite"

// Tag marks byonas's snapshots in the repository.
const Tag = "byonas-offsite"

// Keep is how many copies stay, as restic forget's options.
var Keep = []string{"--keep-daily", "7", "--keep-weekly", "5", "--keep-monthly", "12"}

// Late is when the copy turns orange on the page, Overdue when byonas mails
// about it: it runs every day.
const (
	Late    = 26 * time.Hour
	Overdue = 72 * time.Hour
)

// States of the copy.
const (
	StateOK      = "ok"
	StateLate    = "late"
	StateOverdue = "overdue"
)

// Target is where the copy goes.
type Target struct {
	Kind string `json:"kind"`
	// SFTP: the server and the folder, relative to the account's home
	// unless it starts with a slash.
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
	User string `json:"user,omitempty"`
	Path string `json:"path,omitempty"`
	// Account: a cloud sync account and the folder in it (Path).
	Account string `json:"account,omitempty"`
}

// Config is what is set up.
type Config struct {
	Target
	Datasets []string `json:"datasets"`
	// At is the time of day the copy runs, HH:MM.
	At      string    `json:"at"`
	Created time.Time `json:"created"`
}

// Run is one copy.
type Run struct {
	Start   time.Time `json:"start"`
	End     time.Time `json:"end"`
	OK      bool      `json:"ok"`
	Error   string    `json:"error,omitempty"`
	Stopped bool      `json:"stopped,omitempty"`
	// What restic did.
	Snapshot     string `json:"snapshot,omitempty"`
	FilesNew     int    `json:"files_new"`
	FilesChanged int    `json:"files_changed"`
	DataAdded    int64  `json:"data_added"`
	Files        int    `json:"files"`
	Bytes        int64  `json:"bytes"`
	// Unreadable is how many files restic could not read.
	Unreadable int `json:"unreadable,omitempty"`
	// Pruned: old copies were removed from the repository too.
	Pruned bool `json:"pruned,omitempty"`
}

// State is what the runs leave behind.
type State struct {
	Last      *Run      `json:"last,omitempty"`
	LastOK    *Run      `json:"last_ok,omitempty"`
	LastPrune time.Time `json:"last_prune"`
}

// Progress is what a run is doing.
type Progress struct {
	// Phase: snapshot, backup, forget or prune.
	Phase    string               `json:"phase"`
	Start    time.Time            `json:"start"`
	Progress *agentproto.Progress `json:"progress,omitempty"`
}

// Dataset is a filesystem the copy can include.
type Dataset struct {
	Name       string `json:"name"`
	Mountpoint string `json:"mountpoint"`
	Mounted    bool   `json:"mounted"`
	Used       uint64 `json:"used"`
}

// Status is what offsite.status returns.
type Status struct {
	// Installed: restic is there; SSH: ssh and ssh-keygen are.
	Installed bool    `json:"installed"`
	SSH       bool    `json:"ssh"`
	Config    *Config `json:"config,omitempty"`
	// Repository is the target as restic writes it.
	Repository string `json:"repository,omitempty"`
	PublicKey  string `json:"public_key,omitempty"`
	// HostKeys are the fingerprints of the SFTP server's keys, as first seen.
	HostKeys []string  `json:"host_keys,omitempty"`
	Accounts []string  `json:"accounts"`
	Datasets []Dataset `json:"datasets"`
	Hostname string    `json:"hostname"`
	Running  bool      `json:"running"`
	Progress *Progress `json:"progress,omitempty"`
	Last     *Run      `json:"last,omitempty"`
	LastOK   *Run      `json:"last_ok,omitempty"`
	Next     int64     `json:"next,omitempty"`
	State    string    `json:"state,omitempty"`
	Keep     []string  `json:"keep"`
}

// Manager reads and changes the off-site copy.
type Manager struct {
	Log *slog.Logger
	// Where the pieces are; tests point them elsewhere.
	ConfigFile   string
	Dir          string // the password, the SSH key and the server's host keys
	StateFile    string
	ProgressFile string
	CacheDir     string
	DropIn       string // the timer's time
	Restic       string
	Rclone       string
	RcloneConfig string
	Systemctl    func(ctx context.Context, args ...string) (string, error)
	ListDatasets func(ctx context.Context) ([]zfs.Dataset, error)
	Now          func() time.Time
	mu           sync.Mutex
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{
		Log:          log,
		ConfigFile:   "/etc/byonas/offsite.json",
		Dir:          "/etc/byonas/offsite",
		StateFile:    filepath.Join(statedir.Dir, "offsite.json"),
		ProgressFile: "/run/byonas/offsite-progress.json",
		CacheDir:     "/var/cache/byonas/restic",
		DropIn:       "/etc/systemd/system/" + Unit + ".timer.d/byonas.conf",
		Restic:       "/usr/bin/restic",
		Rclone:       "/usr/bin/rclone",
		RcloneConfig: "/etc/rclone/rclone.conf",
		Systemctl: func(ctx context.Context, args ...string) (string, error) {
			return command(ctx, "systemctl", args...)
		},
		ListDatasets: zfs.ListDatasets,
		Now:          time.Now,
	}
}

func (m *Manager) password() string   { return filepath.Join(m.Dir, "password") }
func (m *Manager) key() string        { return filepath.Join(m.Dir, "id_ed25519") }
func (m *Manager) knownHosts() string { return filepath.Join(m.Dir, "known_hosts") }

var env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "SYSTEMD_PAGER=", "SYSTEMD_COLORS=0"}

func command(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = env
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil {
		if msg := strings.TrimSpace(errOut.String()); msg != "" {
			err = errors.New(lastLine(msg))
		}
	}
	return out.String(), err
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Repository is the target as restic writes it.
func (t Target) Repository() string {
	if t.Kind == Account {
		return "rclone:" + t.Account + ":" + t.Path
	}
	// URL form, for the port: one slash before a path relative to the
	// home folder, two before an absolute one.
	return fmt.Sprintf("sftp://%s@%s/%s", t.User, net.JoinHostPort(t.Host, strconv.Itoa(t.Port)), t.Path)
}

// sshCommand is how restic reaches the SFTP server: with byonas's own key,
// never asking anything, and trusting the server's key as first seen.
func (m *Manager) sshCommand(t Target) string {
	return strings.Join([]string{"ssh", "-i", m.key(), "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new", "-o", "UserKnownHostsFile=" + m.knownHosts(),
		"-o", "ServerAliveInterval=60", "-o", "ConnectTimeout=20",
		"-p", strconv.Itoa(t.Port), t.User + "@" + t.Host, "-s", "sftp"}, " ")
}

// restic is a restic command on the repository of t.
func (m *Manager) restic(ctx context.Context, t Target, password string, args ...string) *exec.Cmd {
	base := []string{"--repo", t.Repository(), "--password-file", password, "--cache-dir", m.CacheDir}
	switch t.Kind {
	case SFTP:
		base = append(base, "-o", "sftp.command="+m.sshCommand(t))
	case Account:
		base = append(base, "-o", "rclone.program="+m.Rclone)
	}
	cmd := exec.CommandContext(ctx, m.Restic, append(base, args...)...)
	cmd.Env = append(slices.Clone(env), "RCLONE_CONFIG="+m.RcloneConfig)
	// Stopped: restic gets an interrupt, so it removes its lock.
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = time.Minute
	return cmd
}

// resticError is what went wrong, from restic's complaint: its Fatal line,
// after what ssh said about the connection.
func resticError(stderr string) string {
	var ssh []string
	fatal := ""
	for l := range strings.SplitSeq(stderr, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "Fatal: "):
			fatal = strings.TrimPrefix(l, "Fatal: ")
		case strings.Contains(l, "Permission denied"), strings.Contains(l, "Host key verification failed"),
			strings.Contains(l, "REMOTE HOST IDENTIFICATION HAS CHANGED"), strings.Contains(l, "Could not resolve"),
			strings.Contains(l, "Connection refused"), strings.Contains(l, "timed out"), strings.Contains(l, "No route to host"):
			ssh = append(ssh, strings.TrimPrefix(l, "subprocess ssh: "))
		}
	}
	if fatal == "" {
		fatal = lastLine(stderr)
	}
	return strings.Join(append(ssh, fatal), ": ")
}

// Exit codes of restic 0.17 and later.
const (
	exitIncomplete    = 3
	exitNoRepository  = 10
	exitWrongPassword = 12
)

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (m *Manager) config() (*Config, error) {
	data, err := os.ReadFile(m.ConfigFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", m.ConfigFile, err)
	}
	return &c, nil
}

func (m *Manager) state() State {
	var st State
	if data, err := os.ReadFile(m.StateFile); err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

// accounts are the remotes in rclone.conf.
func (m *Manager) accounts() []string {
	data, err := os.ReadFile(m.RcloneConfig)
	if err != nil {
		return []string{}
	}
	list := []string{}
	for l := range strings.SplitSeq(string(data), "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") && strings.HasSuffix(l, "]") {
			list = append(list, l[1:len(l)-1])
		}
	}
	return list
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Status returns the copy as it is set up and how its runs go.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	host, _ := os.Hostname()
	st := Status{
		Installed: exists(m.Restic), SSH: exists("/usr/bin/ssh") && exists("/usr/bin/ssh-keygen"),
		Accounts: m.accounts(), Datasets: []Dataset{}, Hostname: host, Keep: Keep,
	}
	cfg, err := m.config()
	if err != nil {
		return st, err
	}
	if key, err := os.ReadFile(m.key() + ".pub"); err == nil {
		st.PublicKey = strings.TrimSpace(string(key))
	}
	if list, err := m.ListDatasets(ctx); err == nil {
		for _, d := range list {
			if d.Type == "filesystem" && strings.HasPrefix(d.Mountpoint, "/") {
				st.Datasets = append(st.Datasets, Dataset{Name: d.Name, Mountpoint: d.Mountpoint, Mounted: d.Mounted, Used: d.Used})
			}
		}
	}
	if cfg == nil {
		return st, nil
	}
	st.Config, st.Repository = cfg, cfg.Repository()
	if cfg.Kind == SFTP {
		st.HostKeys = hostKeys(ctx, m.knownHosts())
	}
	s := m.state()
	st.Last, st.LastOK = s.Last, s.LastOK
	st.State = state(m.Now(), s.LastOK, cfg.Created)

	out, err := m.Systemctl(ctx, "show", "--timestamp=unix", "-p", "ActiveState", "--value", Unit+".service")
	st.Running = err == nil && strings.TrimSpace(out) == "activating"
	if st.Running {
		var p Progress
		if data, err := os.ReadFile(m.ProgressFile); err == nil && json.Unmarshal(data, &p) == nil {
			st.Progress = &p
		}
	}
	if out, err := m.Systemctl(ctx, "show", "--timestamp=unix", "-p", "ActiveState,TimersCalendar", Unit+".timer"); err == nil &&
		strings.Contains(out, "ActiveState=active") {
		st.Next = nextElapse(out)
	}
	return st, nil
}

// state says how the copy is doing: by its last good run, or, before the
// first one, by when it was set up.
func state(now time.Time, lastOK *Run, created time.Time) string {
	since := created
	if lastOK != nil {
		since = lastOK.End
	}
	switch age := now.Sub(since); {
	case lastOK != nil && age < Late:
		return StateOK
	case age < Overdue:
		return StateLate
	default:
		return StateOverdue
	}
}

// nextElapse is the soonest next_elapse=@<unix> in TimersCalendar.
func nextElapse(v string) int64 {
	var next int64
	for part := range strings.SplitSeq(v, "next_elapse=@") {
		f, _, _ := strings.Cut(part, " ")
		if n, err := strconv.ParseInt(f, 10, 64); err == nil && n > 0 && (next == 0 || n < next) {
			next = n
		}
	}
	return next
}

// hostKeys are the fingerprints in a known_hosts file.
func hostKeys(ctx context.Context, file string) []string {
	if !exists(file) {
		return nil
	}
	out, err := command(ctx, "ssh-keygen", "-l", "-f", file)
	if err != nil {
		return nil
	}
	var keys []string
	for l := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		// 256 SHA256:abc host (ED25519)
		f := strings.Fields(l)
		if len(f) >= 4 {
			keys = append(keys, f[1]+" "+strings.Trim(f[len(f)-1], "()"))
		}
	}
	return keys
}

var (
	hostName    = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,252})$`)
	userName    = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]{0,63}$`)
	accountName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	repoPath    = regexp.MustCompile(`^[A-Za-z0-9._/~-]{1,255}$`)
	timeOfDay   = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

// check says what is wrong with a target.
func (t *Target) check(accounts []string) error {
	switch t.Kind {
	case SFTP:
		if !hostName.MatchString(t.Host) && net.ParseIP(t.Host) == nil {
			return rpc.BadRequest("%q is not a host name or an IP address", t.Host)
		}
		if t.Port == 0 {
			t.Port = 22
		}
		if t.Port < 1 || t.Port > 65535 {
			return rpc.BadRequest("a port is a number from 1 to 65535")
		}
		if !userName.MatchString(t.User) {
			return rpc.BadRequest("%q is not a user name", t.User)
		}
		t.Account = ""
	case Account:
		if !accountName.MatchString(t.Account) || !slices.Contains(accounts, t.Account) {
			return rpc.BadRequest("there is no cloud sync account %q", t.Account)
		}
		if strings.HasPrefix(t.Path, "/") {
			return rpc.BadRequest("the folder is one in the account, without a slash in front")
		}
		t.Host, t.Port, t.User = "", 0, ""
	default:
		return rpc.BadRequest("the copy goes to an SFTP server or a cloud sync account")
	}
	if !repoPath.MatchString(t.Path) || slices.Contains(strings.Split(t.Path, "/"), "..") || strings.HasSuffix(t.Path, "/") {
		return rpc.BadRequest("a folder name is letters, digits, dots, dashes, underscores and slashes")
	}
	return nil
}

// checkDatasets says what is wrong with the chosen datasets.
func checkDatasets(names []string, all []Dataset) error {
	if len(names) == 0 {
		return rpc.BadRequest("choose at least one dataset")
	}
	seen := map[string]bool{}
	for _, n := range names {
		if seen[n] {
			return rpc.BadRequest("%s is chosen twice", n)
		}
		seen[n] = true
		if !slices.ContainsFunc(all, func(d Dataset) bool { return d.Name == n }) {
			return rpc.BadRequest("there is no dataset %s with a mountpoint", n)
		}
	}
	return nil
}

// SetupArgs sets the copy up.
type SetupArgs struct {
	Target
	// Password of a copy made before, to go on with it; empty for a new one.
	Password string   `json:"password"`
	Datasets []string `json:"datasets"`
	At       string   `json:"at"`
}

// UpdateArgs changes what is copied and when.
type UpdateArgs struct {
	Datasets []string `json:"datasets"`
	At       string   `json:"at"`
}

func (m *Manager) datasets(ctx context.Context) ([]Dataset, error) {
	list, err := m.ListDatasets(ctx)
	if err != nil {
		return nil, err
	}
	var out []Dataset
	for _, d := range list {
		if d.Type == "filesystem" && strings.HasPrefix(d.Mountpoint, "/") {
			out = append(out, Dataset{Name: d.Name, Mountpoint: d.Mountpoint, Mounted: d.Mounted, Used: d.Used})
		}
	}
	return out, nil
}

// MakeKey makes the SSH key the NAS logs in to an SFTP server with, if
// there is none, and returns its public half.
func (m *Manager) MakeKey(ctx context.Context) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return "", err
	}
	if !exists(m.key()) {
		host, _ := os.Hostname()
		if _, err := command(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "byonas@"+host, "-f", m.key()); err != nil {
			return "", fmt.Errorf("ssh-keygen: %w", err)
		}
		m.Log.Info("off-site copy: SSH key made")
	}
	key, err := os.ReadFile(m.key() + ".pub")
	return strings.TrimSpace(string(key)), err
}

// Setup sets the copy up: it opens the repository with the password given,
// or makes a new one with a new password, turns the timer on and starts the
// first copy.
func (m *Manager) Setup(ctx context.Context, a SetupArgs) error {
	if !exists(m.Restic) {
		return rpc.BadRequest("restic is not installed")
	}
	t := a.Target
	if err := t.check(m.accounts()); err != nil {
		return err
	}
	if !timeOfDay.MatchString(a.At) {
		return rpc.BadRequest("the time is HH:MM, such as 02:30")
	}
	all, err := m.datasets(ctx)
	if err != nil {
		return err
	}
	if err := checkDatasets(a.Datasets, all); err != nil {
		return err
	}
	if a.Password != "" && (len(a.Password) > 1024 || strings.ContainsAny(a.Password, "\r\n")) {
		return rpc.BadRequest("that is not a password byonas can use")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cfg, err := m.config(); err != nil {
		return err
	} else if cfg != nil {
		return rpc.BadRequest("the off-site copy is set up already: remove it first to choose another place")
	}
	if t.Kind == SFTP && !exists(m.key()) {
		return rpc.BadRequest("make the NAS's SSH key first and give it to the server")
	}
	if err := os.MkdirAll(m.Dir, 0o700); err != nil {
		return err
	}
	// A new place: trust the server's key as it is now.
	if err := os.Remove(m.knownHosts()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	password := a.Password
	if password == "" {
		b := make([]byte, 32)
		rand.Read(b)
		password = base64.RawURLEncoding.EncodeToString(b)
	}
	if err := writeFile(m.password(), []byte(password+"\n"), 0o600); err != nil {
		return err
	}
	keep := false
	defer func() {
		if !keep {
			os.Remove(m.password())
		}
	}()
	if err := m.open(ctx, t, a.Password != ""); err != nil {
		return err
	}

	cfg := Config{Target: t, Datasets: a.Datasets, At: a.At, Created: m.Now().UTC()}
	if err := m.saveConfig(cfg); err != nil {
		return err
	}
	keep = true
	if err := m.schedule(ctx, a.At); err != nil {
		return err
	}
	// The first copy starts at once, not at the next time of day.
	if _, err := m.Systemctl(ctx, "start", "--no-block", Unit+".service"); err != nil {
		return err
	}
	m.Log.Info("off-site copy set up", "repository", t.Repository(), "datasets", a.Datasets, "at", a.At)
	return nil
}

// open checks that restic opens the repository with the password, or, when
// there is none yet, makes it. given: the password came from the person, so
// a new repository is fine but a wrong password is theirs to fix.
func (m *Manager) open(ctx context.Context, t Target, given bool) error {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var errOut bytes.Buffer
	cmd := m.restic(ctx, t, m.password(), "cat", "config")
	cmd.Stderr = &errOut
	err := cmd.Run()
	switch code := exitCode(err); {
	case err == nil:
		m.Log.Info("off-site copy: repository there already", "repository", t.Repository())
		return nil
	case code == exitWrongPassword && given:
		return rpc.BadRequest("restic does not open the copy at this place with that password")
	case code == exitWrongPassword:
		return rpc.BadRequest("there is a copy at this place already, made with another password: give that password, or choose another folder")
	case code != exitNoRepository:
		return rpc.BadRequest("byonas cannot reach the place: %s", resticError(errOut.String()))
	}
	errOut.Reset()
	cmd = m.restic(ctx, t, m.password(), "init")
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		return rpc.BadRequest("restic cannot make the copy there: %s", resticError(errOut.String()))
	}
	m.Log.Info("off-site copy: repository made", "repository", t.Repository())
	return nil
}

func (m *Manager) saveConfig(cfg Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(m.ConfigFile, append(data, '\n'), 0o600)
}

// schedule writes the timer's time and turns it on.
func (m *Manager) schedule(ctx context.Context, at string) error {
	dropIn := "# Written by byonas: when the off-site copy runs.\n[Timer]\nOnCalendar=\nOnCalendar=*-*-* " + at + "\n"
	if err := writeFile(m.DropIn, []byte(dropIn), 0o644); err != nil {
		return err
	}
	if _, err := m.Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := m.Systemctl(ctx, "enable", Unit+".timer"); err != nil {
		return err
	}
	_, err := m.Systemctl(ctx, "restart", Unit+".timer")
	return err
}

// Update changes the datasets and the time.
func (m *Manager) Update(ctx context.Context, a UpdateArgs) error {
	if !timeOfDay.MatchString(a.At) {
		return rpc.BadRequest("the time is HH:MM, such as 02:30")
	}
	all, err := m.datasets(ctx)
	if err != nil {
		return err
	}
	if err := checkDatasets(a.Datasets, all); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.config()
	if err != nil {
		return err
	}
	if cfg == nil {
		return rpc.BadRequest("the off-site copy is not set up")
	}
	cfg.Datasets, cfg.At = a.Datasets, a.At
	if err := m.saveConfig(*cfg); err != nil {
		return err
	}
	if err := m.schedule(ctx, a.At); err != nil {
		return err
	}
	m.Log.Info("off-site copy changed", "datasets", a.Datasets, "at", a.At)
	return nil
}

// Remove stops the copy here. The copy itself stays where it is, and the
// SSH key stays so the server need not learn a new one.
func (m *Manager) Remove(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := m.config()
	if err != nil {
		return err
	}
	if cfg == nil {
		return rpc.BadRequest("the off-site copy is not set up")
	}
	m.Systemctl(ctx, "disable", "--now", Unit+".timer")
	m.Systemctl(ctx, "stop", Unit+".service")
	for _, f := range []string{m.ConfigFile, m.password(), m.knownHosts(), m.DropIn, m.StateFile} {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	m.Systemctl(ctx, "daemon-reload")
	m.Systemctl(ctx, "reset-failed", Unit+".service")
	m.Log.Info("off-site copy removed", "repository", cfg.Repository())
	return nil
}

// Start makes a copy now; Stop stops the one that runs.
func (m *Manager) Start(ctx context.Context) error {
	if cfg, err := m.config(); err != nil {
		return err
	} else if cfg == nil {
		return rpc.BadRequest("the off-site copy is not set up")
	}
	_, err := m.Systemctl(ctx, "start", "--no-block", Unit+".service")
	return err
}

func (m *Manager) Stop(ctx context.Context) error {
	_, err := m.Systemctl(ctx, "stop", "--no-block", Unit+".service")
	return err
}

// Recovery is the sheet to keep somewhere else than on the NAS.
type Recovery struct {
	Filename string `json:"filename"`
	Text     string `json:"text"`
}

// Recovery returns the recovery sheet: the place, the password and how to
// get the files back without byonas.
func (m *Manager) Recovery() (Recovery, error) {
	cfg, err := m.config()
	if err != nil {
		return Recovery{}, err
	}
	if cfg == nil {
		return Recovery{}, rpc.BadRequest("the off-site copy is not set up")
	}
	pw, err := os.ReadFile(m.password())
	if err != nil {
		return Recovery{}, err
	}
	host, _ := os.Hostname()
	return Recovery{Filename: "byonas-offsite-" + host + ".txt", Text: recoverySheet(*cfg, host, strings.TrimSpace(string(pw)))}, nil
}

func recoverySheet(cfg Config, host, password string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Off-site copy of %s, made by byonas\n\n", host)
	b.WriteString("Keep this sheet somewhere other than on the NAS: in a password manager, or printed.\n")
	b.WriteString("The copy is encrypted: without this password nobody can read it, you included.\n\n")
	fmt.Fprintf(&b, "Repository: %s\n", cfg.Repository())
	fmt.Fprintf(&b, "Password:   %s\n", password)
	fmt.Fprintf(&b, "Datasets:   %s\n\n", strings.Join(cfg.Datasets, ", "))
	if cfg.Kind == SFTP {
		b.WriteString("The NAS logs in to the server with an SSH key of its own. To get files back on another\n")
		b.WriteString("machine, log in there with the account's password, or add that machine's key to the account.\n\n")
	} else {
		fmt.Fprintf(&b, "The copy is in the cloud account %s. On another machine, set the same account up in\n", cfg.Account)
		fmt.Fprintf(&b, "rclone (rclone config) under the name %s.\n\n", cfg.Account)
	}
	b.WriteString("Getting files back with restic (https://restic.net), on any machine:\n\n")
	fmt.Fprintf(&b, "  export RESTIC_REPOSITORY='%s'\n", cfg.Repository())
	fmt.Fprintf(&b, "  export RESTIC_PASSWORD='%s'\n", password)
	b.WriteString("  restic snapshots\n")
	b.WriteString("  restic restore latest --target /restore\n")
	if len(cfg.Datasets) > 0 {
		b.WriteString("  restic restore latest --target /restore --include <the dataset's folder>\n")
	}
	b.WriteString("\nThe files come back under /restore with the folders they had on the NAS.\n")
	b.WriteString("On a new byonas, set the off-site copy up with the same place and this password to go on with it.\n")
	return b.String()
}

func writeFile(file string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleStatus is offsite.status.
func (m *Manager) HandleStatus(ctx context.Context, _ json.RawMessage) (any, error) {
	return m.Status(ctx)
}

// HandleKey is offsite.key.
func (m *Manager) HandleKey(ctx context.Context, _ json.RawMessage) (any, error) {
	key, err := m.MakeKey(ctx)
	return struct {
		PublicKey string `json:"public_key"`
	}{key}, err
}

// HandleSetup is offsite.setup.
func (m *Manager) HandleSetup(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SetupArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Setup(ctx, a)
}

// HandleUpdate is offsite.update.
func (m *Manager) HandleUpdate(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[UpdateArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Update(ctx, a)
}

// HandleRemove is offsite.remove.
func (m *Manager) HandleRemove(ctx context.Context, _ json.RawMessage) (any, error) {
	return struct{}{}, m.Remove(ctx)
}

// HandleStart is offsite.run.
func (m *Manager) HandleStart(ctx context.Context, _ json.RawMessage) (any, error) {
	return struct{}{}, m.Start(ctx)
}

// HandleStop is offsite.stop.
func (m *Manager) HandleStop(ctx context.Context, _ json.RawMessage) (any, error) {
	return struct{}{}, m.Stop(ctx)
}

// HandleRecovery is offsite.recovery.
func (m *Manager) HandleRecovery(context.Context, json.RawMessage) (any, error) {
	return m.Recovery()
}

// Package backup makes the NAS the place other machines back up to: restic's
// REST server as Debian ships it (restic-rest-server), with one account and
// one repository per machine.
//
// byonas keeps its settings where Debian keeps them: BACKUP_DIR and the
// options in /etc/default/restic-rest-server, the accounts in
// /etc/restic-rest-server/users.htpasswd. The server runs append-only, so a
// machine can add backups but not remove or change them, and with private
// repositories, so a machine reaches only its own. Each repository has two
// keys: the machine's, and byonas's own in /etc/byonas/backup. With its key
// byonas reads the snapshots for the page and runs the retention, which an
// append-only machine cannot.
package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Where restic-rest-server and byonas keep what this package manages.
const (
	DefaultFile = "/etc/default/restic-rest-server"
	Htpasswd    = "/etc/restic-rest-server/users.htpasswd"
	TLSDir      = "/etc/restic-rest-server/byonas"
	KeyDir      = "/etc/byonas/backup"
	Unit        = "restic-rest-server.service"
	Account     = "restic-rest-server"
	Port        = 8000
)

// Retention is what the daily run keeps of every machine's backups.
var Retention = []string{"--keep-daily", "7", "--keep-weekly", "5", "--keep-monthly", "12"}

// RetentionText says Retention in words, for the page.
const RetentionText = "the last 7 days, 5 weeks and 12 months: one backup of each"

// Status is what backup.status returns.
type Status struct {
	// Installed: restic-rest-server and restic are there.
	Installed bool `json:"installed"`
	// Dir is BACKUP_DIR, "" while backups are not set up.
	Dir string `json:"dir,omitempty"`
	// Byonas: byonas wrote the server's settings. When another did, byonas
	// shows the machines but leaves the settings alone.
	Byonas  bool `json:"byonas"`
	Running bool `json:"running"`
	Port    int  `json:"port,omitempty"`
	// TLS is the certificate the server has: letsencrypt or self-signed.
	TLS string `json:"tls,omitempty"`
	// Fingerprint is the SHA-256 of that certificate; Certificate is the
	// certificate itself when it is self-signed, for restic's --cacert.
	Fingerprint string    `json:"fingerprint,omitempty"`
	Certificate string    `json:"certificate,omitempty"`
	Machines    []Machine `json:"machines"`
	Retention   string    `json:"retention"`
}

// Machine is one machine that backs up to the NAS.
type Machine struct {
	Name string `json:"name"`
	// State is ok, late, overdue or error.
	State string `json:"state"`
	// Access: the machine has an account. Without one, its backups stay
	// but it cannot add new ones.
	Access    bool      `json:"access"`
	Snapshots int       `json:"snapshots"`
	Last      *Snapshot `json:"last,omitempty"`
	// Created is when the repository was made.
	Created time.Time `json:"created"`
	// Size is what the repository takes, in bytes.
	Size int64 `json:"size"`
	// Sent is what its data packs take: what backups sent, without the
	// key and config files a new repository already has.
	Sent  int64  `json:"sent"`
	Error string `json:"error,omitempty"`
}

// SetupArgs are the arguments of backup.setup.
type SetupArgs struct {
	Dir string `json:"dir"`
}

// NameArgs are the arguments of backup.add.
type NameArgs struct {
	Name string `json:"name"`
}

// RemoveArgs are the arguments of backup.remove. Data also deletes the
// machine's backups; without it, only its account goes.
type RemoveArgs struct {
	Name string `json:"name"`
	Data bool   `json:"data"`
}

// Added is what backup.add returns: everything a machine needs to back up,
// shown once. byonas keeps only the password hash and its own key.
type Added struct {
	Name         string `json:"name"`
	User         string `json:"user"`
	Password     string `json:"password"`
	RepoPassword string `json:"repo_password"`
	Path         string `json:"path"`
	Port         int    `json:"port"`
	Fingerprint  string `json:"fingerprint,omitempty"`
	Certificate  string `json:"certificate,omitempty"`
}

// Manager sets up the server and its machines.
type Manager struct {
	DefaultFile, Htpasswd, TLSDir, KeyDir string
	// ACMEDir holds byonas's Let's Encrypt certificate, SelfDir the
	// self-signed one byonas-web makes; the server gets a copy of the
	// first that is there.
	ACMEDir, SelfDir string
	Server, Restic   string
	Log              *slog.Logger

	mu      sync.Mutex
	cacheMu sync.Mutex
	cache   map[string]cached
	// reading are the repositories being read now, by name and stamp,
	// under cacheMu: a second look waits for that read instead of
	// starting its own.
	reading map[string]*reading
	// listings are folders of snapshots as read, under cacheMu.
	listings  map[string]Listing
	now       func() time.Time
	systemctl func(ctx context.Context, args ...string) (string, error)
	runner    func() (*runner, error)
}

// reading is one read of a repository; c is set before done closes.
type reading struct {
	done chan struct{}
	c    cached
}

// readTimeout bounds one read of a repository: restic snapshots and the
// size of every file in it, from disks that may have to spin up first.
const readTimeout = 5 * time.Minute

// cached is a machine as last read, and the state of its repository then.
type cached struct {
	stamp   string
	machine Machine
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	m := &Manager{
		DefaultFile: DefaultFile, Htpasswd: Htpasswd, TLSDir: TLSDir, KeyDir: KeyDir,
		ACMEDir: "/etc/byonas/acme", SelfDir: "/var/lib/byonas/tls",
		Server: "/usr/bin/restic-rest-server", Restic: "/usr/bin/restic",
		Log: log, cache: map[string]cached{}, listings: map[string]Listing{}, now: time.Now, systemctl: systemctl,
	}
	m.runner = func() (*runner, error) { return newRunner(m.Restic, Account) }
	return m
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Status reads the server's settings and every machine.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	st := Status{Installed: exists(m.Server) && exists(m.Restic), Machines: []Machine{}, Retention: RetentionText}
	cfg, err := readConfig(m.DefaultFile)
	if err != nil {
		return st, err
	}
	st.Dir, st.Byonas, st.Port = cfg.Dir, cfg.Byonas, cfg.Port()
	if out, _ := m.systemctl(ctx, "is-active", Unit); out == "active" {
		st.Running = true
	}
	st.TLS, st.Fingerprint, st.Certificate = m.tlsInfo()
	if st.Dir == "" {
		return st, nil
	}
	users, err := readUsers(m.Htpasswd)
	if err != nil {
		return st, err
	}
	repos, err := repositories(st.Dir)
	if err != nil {
		return st, err
	}
	names := slices.Clone(repos)
	for _, u := range users {
		if !slices.Contains(names, u) {
			names = append(names, u)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		st.Machines = append(st.Machines, m.machine(ctx, st.Dir, name, slices.Contains(users, name), slices.Contains(repos, name)))
	}
	return st, nil
}

// repositories are the folders in dir that hold a restic repository.
func repositories(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && exists(filepath.Join(dir, e.Name(), "config")) {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// machine reads one machine. Reading a repository opens its key, which
// takes restic about a second on purpose; the result is kept until a new
// snapshot arrives or one is removed.
func (m *Manager) machine(ctx context.Context, dir, name string, access, repo bool) Machine {
	mc := Machine{Name: name, Access: access, State: StateError}
	if !repo {
		mc.Error = fmt.Sprintf("There is an account %s but no repository in %s.", name, filepath.Join(dir, name))
		return mc
	}
	path := filepath.Join(dir, name)
	if fi, err := os.Stat(filepath.Join(path, "config")); err == nil {
		mc.Created = fi.ModTime()
	}
	key, err := os.ReadFile(filepath.Join(m.KeyDir, name+".key"))
	if err != nil {
		mc.Error = "byonas has no key to this repository: it was not made by byonas."
		return mc
	}
	stamp := repoStamp(path)
	m.cacheMu.Lock()
	c, ok := m.cache[name]
	m.cacheMu.Unlock()
	if !ok || c.stamp != stamp {
		c = m.readOnce(ctx, name, stamp, func(ctx context.Context) Machine {
			return m.read(ctx, path, strings.TrimSpace(string(key)), mc)
		})
		if c.stamp == "" {
			mc.Error = "byonas is still reading this repository."
			return mc
		}
	}
	out := c.machine
	out.Access = access
	if out.Error == "" {
		out.State = state(m.now(), out.Last, out.Created)
	}
	return out
}

// readOnce reads a repository once for everyone who asks meanwhile. The
// read runs on its own clock, not the caller's: right after byonasd starts,
// a cold read can take minutes, and every overview in that time would
// otherwise start one more. A caller that stops waiting gets an empty
// cached.
func (m *Manager) readOnce(ctx context.Context, name, stamp string, read func(context.Context) Machine) cached {
	key := name + "\x00" + stamp
	m.cacheMu.Lock()
	if m.reading == nil {
		m.reading = map[string]*reading{}
	}
	r := m.reading[key]
	if r == nil {
		r = &reading{done: make(chan struct{})}
		m.reading[key] = r
		go func() {
			rctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			defer cancel()
			c := cached{stamp: stamp, machine: read(rctx)}
			m.cacheMu.Lock()
			// An error (a lock, a busy disk) is read again next time.
			if c.machine.Error == "" {
				m.cache[name] = c
			}
			r.c = c
			delete(m.reading, key)
			m.cacheMu.Unlock()
			close(r.done)
		}()
	}
	m.cacheMu.Unlock()
	select {
	case <-r.done:
		return r.c
	case <-ctx.Done():
		return cached{}
	}
}

// repoStamp changes when a snapshot is added or removed, or the data grows.
func repoStamp(path string) string {
	var b strings.Builder
	for _, sub := range []string{"snapshots", "index"} {
		if fi, err := os.Stat(filepath.Join(path, sub)); err == nil {
			fmt.Fprintf(&b, "%s:%d;", sub, fi.ModTime().UnixNano())
		}
	}
	return b.String()
}

func (m *Manager) read(ctx context.Context, path, key string, mc Machine) Machine {
	r, err := m.runner()
	if err != nil {
		mc.Error = err.Error()
		return mc
	}
	out, err := r.run(ctx, path, key, "", "snapshots", "--json", "--no-lock")
	if err == nil {
		mc.Snapshots, mc.Last, err = parseSnapshots(out)
	}
	if err != nil {
		mc.Error = err.Error()
		return mc
	}
	mc.Size = dirSize(path)
	mc.Sent = dirSize(filepath.Join(path, "data"))
	return mc
}

func dirSize(path string) int64 {
	var size int64
	filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if fi, err := d.Info(); err == nil {
				size += fi.Size()
			}
		}
		return nil
	})
	return size
}

// checkDir refuses a folder rest-server cannot use under its systemd unit
// (ProtectSystem=full, ProtectHome=yes), or one its option line would split.
func checkDir(dir string) error {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || dir == "/" {
		return rpc.BadRequest("give the full path of a folder, such as /tank/backups")
	}
	if strings.ContainsAny(dir, " \t\n\"'\\$`") {
		return rpc.BadRequest("the folder's path cannot hold spaces, quotes, $ or backslashes")
	}
	for _, p := range []string{"/etc", "/usr", "/boot", "/efi", "/home", "/root", "/run", "/proc", "/sys", "/dev", "/tmp", "/var/tmp"} {
		if dir == p || strings.HasPrefix(dir, p+"/") {
			return rpc.BadRequest("rest-server cannot write under %s (its systemd unit protects it): pick a dataset or folder elsewhere", p)
		}
	}
	fi, err := os.Stat(dir)
	if err != nil {
		return rpc.BadRequest("%s does not exist: create the dataset or folder first", dir)
	}
	if !fi.IsDir() {
		return rpc.BadRequest("%s is not a folder", dir)
	}
	return nil
}

// Setup makes dir the place for the backups and starts the server.
func (m *Manager) Setup(ctx context.Context, a SetupArgs) error {
	if err := checkDir(a.Dir); err != nil {
		return err
	}
	if !exists(m.Server) || !exists(m.Restic) {
		return rpc.Unavailable("restic-rest-server is not installed: apt install restic-rest-server restic")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := readConfig(m.DefaultFile)
	if err != nil {
		return err
	}
	if cfg.Dir != "" && !cfg.Byonas {
		return &rpc.Error{Code: rpc.CodeFailed, Message: m.DefaultFile + " was set up by hand (BACKUP_DIR=" + cfg.Dir + "): byonas leaves it alone. Comment out BACKUP_DIR there to let byonas set it up."}
	}
	if cfg.Dir != "" && cfg.Dir != a.Dir {
		if repos, _ := repositories(cfg.Dir); len(repos) > 0 {
			return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("%s holds the backups of %s: byonas does not move them", cfg.Dir, strings.Join(repos, ", "))}
		}
	}
	r, err := m.runner()
	if err != nil {
		return err
	}
	if err := r.chown(a.Dir); err != nil {
		return err
	}
	if err := os.Chmod(a.Dir, 0o750); err != nil {
		return err
	}
	if _, err := m.syncTLS(r); err != nil {
		return err
	}
	if err := writeFile(m.DefaultFile, []byte(configText(a.Dir, m.Htpasswd, m.TLSDir, Port)), 0o644, -1); err != nil {
		return err
	}
	if out, err := m.systemctl(ctx, "enable", Unit); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "systemctl enable: " + out}
	}
	if err := m.restart(ctx, "restart"); err != nil {
		return err
	}
	m.Log.Info("backups set up", "dir", a.Dir)
	return nil
}

// restart restarts the server (how: restart or try-restart) and gives it a
// moment to fail on its settings.
func (m *Manager) restart(ctx context.Context, how string) error {
	if out, err := m.systemctl(ctx, how, Unit); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "restic-rest-server did not start: " + out}
	}
	if how == "try-restart" {
		return nil
	}
	for range 4 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if out, _ := m.systemctl(ctx, "is-active", Unit); out != "active" {
			logs, _ := m.systemctl(ctx, "status", "--no-pager", "--lines=5", Unit)
			return &rpc.Error{Code: rpc.CodeFailed, Message: "restic-rest-server stopped right after starting:\n" + logs}
		}
	}
	return nil
}

// reloadUsers has the server read users.htpasswd again. rest-server 0.13
// does on SIGHUP, and drops the passwords it checked before, so a machine
// that is removed is refused at its next request; a backup that runs is
// not cut off, as it is by a restart. Nothing when the server does not run.
func (m *Manager) reloadUsers(ctx context.Context) error {
	if out, _ := m.systemctl(ctx, "is-active", Unit); out != "active" {
		return nil
	}
	if out, err := m.systemctl(ctx, "kill", "--kill-whom=main", "--signal=SIGHUP", Unit); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "restic-rest-server did not read the accounts again: " + out}
	}
	return nil
}

// configured returns the folder of a server byonas set up.
func (m *Manager) configured() (string, error) {
	cfg, err := readConfig(m.DefaultFile)
	if err != nil {
		return "", err
	}
	if cfg.Dir == "" || !cfg.Byonas {
		return "", &rpc.Error{Code: rpc.CodeFailed, Message: "set up backups first: pick the folder for them"}
	}
	return cfg.Dir, nil
}

// secret is 32 random characters.
func secret() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Add makes an account and a repository for a machine.
func (m *Manager) Add(ctx context.Context, a NameArgs) (Added, error) {
	if err := CheckName(a.Name); err != nil {
		return Added{}, rpc.BadRequest("%v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	dir, err := m.configured()
	if err != nil {
		return Added{}, err
	}
	users, err := readUsers(m.Htpasswd)
	if err != nil {
		return Added{}, err
	}
	repo := filepath.Join(dir, a.Name)
	if slices.Contains(users, a.Name) || exists(repo) {
		return Added{}, rpc.BadRequest("there is a machine %s already", a.Name)
	}
	r, err := m.runner()
	if err != nil {
		return Added{}, err
	}
	var pw, repoPW, key string
	for _, s := range []*string{&pw, &repoPW, &key} {
		if *s, err = secret(); err != nil {
			return Added{}, err
		}
	}
	keyFile := filepath.Join(m.KeyDir, a.Name+".key")
	if err := writeFile(keyFile, []byte(key+"\n"), 0o600, -1); err != nil {
		return Added{}, err
	}
	undo := func() {
		os.RemoveAll(repo)
		os.Remove(keyFile)
	}
	if _, err := r.run(ctx, repo, key, "", "init"); err != nil {
		undo()
		return Added{}, &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	// The new password on stdin: restic reads it there when stdin is not
	// a terminal, and RESTIC_PASSWORD opens the repository.
	if _, err := r.run(ctx, repo, key, repoPW+"\n", "key", "add", "--host", "byonas-"+a.Name); err != nil {
		undo()
		return Added{}, &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	if err := m.setUser(r, a.Name, pw); err != nil {
		undo()
		return Added{}, err
	}
	if err := m.reloadUsers(ctx); err != nil {
		return Added{}, err
	}
	_, fp, cert := m.tlsInfo()
	m.Log.Info("backup machine added", "name", a.Name)
	return Added{Name: a.Name, User: a.Name, Password: pw, RepoPassword: repoPW, Path: "/" + a.Name + "/",
		Port: Port, Fingerprint: fp, Certificate: cert}, nil
}

// setUser changes the htpasswd file: password "" takes the user out.
func (m *Manager) setUser(r *runner, user, password string) error {
	b, err := os.ReadFile(m.Htpasswd)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := setUser(b, user, password)
	if err != nil {
		return err
	}
	gid := -1
	if r.cred != nil {
		gid = int(r.cred.Gid)
	}
	return writeFile(m.Htpasswd, data, 0o640, gid)
}

// Remove takes away a machine's account and, with Data, its backups and
// byonas's key to them.
func (m *Manager) Remove(ctx context.Context, a RemoveArgs) error {
	if err := CheckName(a.Name); err != nil {
		return rpc.BadRequest("%v", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	dir, err := m.configured()
	if err != nil {
		return err
	}
	users, err := readUsers(m.Htpasswd)
	if err != nil {
		return err
	}
	repo := filepath.Join(dir, a.Name)
	if !slices.Contains(users, a.Name) && !exists(repo) {
		return rpc.BadRequest("there is no machine %s", a.Name)
	}
	if slices.Contains(users, a.Name) {
		r, err := m.runner()
		if err != nil {
			return err
		}
		if err := m.setUser(r, a.Name, ""); err != nil {
			return err
		}
		if err := m.reloadUsers(ctx); err != nil {
			return err
		}
	}
	if a.Data && exists(repo) {
		if !exists(filepath.Join(repo, "config")) {
			return &rpc.Error{Code: rpc.CodeFailed, Message: repo + " is not a restic repository: byonas does not delete it"}
		}
		if err := os.RemoveAll(repo); err != nil {
			return err
		}
		os.Remove(filepath.Join(m.KeyDir, a.Name+".key"))
		m.cacheMu.Lock()
		delete(m.cache, a.Name)
		m.cacheMu.Unlock()
	}
	m.Log.Info("backup machine removed", "name", a.Name, "data", a.Data)
	return nil
}

// Run is the daily run: the server gets the current certificate, and the
// retention removes what no longer needs keeping. Errors of one machine do
// not stop the others.
func (m *Manager) Run(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, err := readConfig(m.DefaultFile)
	if err != nil || cfg.Dir == "" {
		return err
	}
	r, err := m.runner()
	if err != nil {
		return err
	}
	var errs []error
	if cfg.Byonas {
		changed, err := m.syncTLS(r)
		if err != nil {
			errs = append(errs, err)
		} else if changed {
			m.Log.Info("certificate renewed, restarting rest-server")
			errs = append(errs, m.restart(ctx, "try-restart"))
		}
	}
	repos, err := repositories(cfg.Dir)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, name := range repos {
		key, err := os.ReadFile(filepath.Join(m.KeyDir, name+".key"))
		if err != nil {
			continue // not byonas's
		}
		if snaps, _ := os.ReadDir(filepath.Join(cfg.Dir, name, "snapshots")); len(snaps) == 0 {
			// Nothing to forget, and prune would throw away what an
			// unfinished first backup sent, which the next one goes on
			// from.
			continue
		}
		repo, password := filepath.Join(cfg.Dir, name), strings.TrimSpace(string(key))
		// A backup the machine broke off (switched off, asleep) leaves its
		// lock behind, and forget needs the repository to itself. unlock
		// removes only stale locks: ones nobody refreshed for half an hour.
		if _, err := r.run(ctx, repo, password, "", "unlock"); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		args := append([]string{"forget", "--prune"}, Retention...)
		if _, err := r.run(ctx, repo, password, "", args...); err != nil {
			if strings.Contains(err.Error(), "repository is already locked") {
				// A backup runs right now; the next run forgets.
				m.Log.Info("retention skipped: a backup is running", "machine", name)
				continue
			}
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			continue
		}
		m.Log.Info("retention done", "machine", name)
	}
	return errors.Join(errs...)
}

// certSource is the certificate byonas-web serves: Let's Encrypt when byonas
// has one, else its self-signed one.
func (m *Manager) certSource() (kind, cert, key string) {
	le, lk := filepath.Join(m.ACMEDir, "fullchain.pem"), filepath.Join(m.ACMEDir, "privkey.pem")
	if exists(le) && exists(lk) {
		return "letsencrypt", le, lk
	}
	return "self-signed", filepath.Join(m.SelfDir, "selfsigned.crt"), filepath.Join(m.SelfDir, "selfsigned.key")
}

// readCert reads the certificate byonas-web serves, and its key. The
// self-signed one is in byonas-web's own folder: a link there leads nowhere
// outside it, and only a certificate with its key counts, so that byonas-web
// cannot have root copy another file.
func (m *Manager) readCert() (cert, key []byte, err error) {
	kind, certFile, keyFile := m.certSource()
	read := os.ReadFile
	if kind == "self-signed" {
		base := filepath.Dir(m.SelfDir)
		root, err := os.OpenRoot(base)
		if err != nil {
			return nil, nil, err
		}
		defer root.Close()
		read = func(file string) ([]byte, error) {
			name, err := filepath.Rel(base, file)
			if err != nil {
				return nil, err
			}
			return root.ReadFile(name)
		}
	}
	if cert, err = read(certFile); err != nil {
		return nil, nil, fmt.Errorf("byonas has no certificate yet (%w): start byonas-web once", err)
	}
	if key, err = read(keyFile); err != nil {
		return nil, nil, err
	}
	if _, err := tls.X509KeyPair(cert, key); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", certFile, err)
	}
	return cert, key, nil
}

// syncTLS gives the server a copy of byonas's certificate it may read:
// rest-server runs as its own account, which cannot read byonas's files.
func (m *Manager) syncTLS(r *runner) (bool, error) {
	cert, key, err := m.readCert()
	if err != nil {
		return false, err
	}
	dc, dk := filepath.Join(m.TLSDir, "cert.pem"), filepath.Join(m.TLSDir, "key.pem")
	oldC, _ := os.ReadFile(dc)
	oldK, _ := os.ReadFile(dk)
	if bytes.Equal(oldC, cert) && bytes.Equal(oldK, key) {
		return false, nil
	}
	gid := -1
	if r.cred != nil {
		gid = int(r.cred.Gid)
	}
	// The server's account has to get into the folder; the key itself is
	// for its group only.
	if err := os.MkdirAll(m.TLSDir, 0o755); err != nil {
		return false, err
	}
	if err := os.Chmod(m.TLSDir, 0o755); err != nil {
		return false, err
	}
	if err := writeFile(dk, key, 0o640, gid); err != nil {
		return false, err
	}
	return true, writeFile(dc, cert, 0o644, -1)
}

// tlsInfo says which certificate the server has and its fingerprint, with
// the certificate itself when it is self-signed.
func (m *Manager) tlsInfo() (kind, fingerprint, certificate string) {
	b, err := os.ReadFile(filepath.Join(m.TLSDir, "cert.pem"))
	if err != nil {
		return "", "", ""
	}
	return CertInfo(b)
}

// CertInfo says what the server's certificate (PEM) is: "self-signed",
// with the certificate itself, or "letsencrypt"; "" when b is none.
func CertInfo(b []byte) (kind, fingerprint, certificate string) {
	block, _ := pem.Decode(b)
	if block == nil {
		return "", "", ""
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", "", ""
	}
	sum := sha256.Sum256(c.Raw)
	fingerprint = hex.EncodeToString(sum[:])
	// Signed by its own key. Not CheckSignatureFrom: that refuses a parent
	// that is no CA, which byonas's self-signed certificate is not.
	if bytes.Equal(c.RawIssuer, c.RawSubject) && c.CheckSignature(c.SignatureAlgorithm, c.RawTBSCertificate, c.Signature) == nil {
		return "self-signed", fingerprint, string(pem.EncodeToMemory(block))
	}
	return "letsencrypt", fingerprint, ""
}

// writeFile replaces file atomically with mode, and group gid unless -1.
func writeFile(file string, data []byte, mode os.FileMode, gid int) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if gid >= 0 {
		if err := tmp.Chown(0, gid); err != nil {
			tmp.Close()
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// HandleStatus is backup.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if err := rpc.DecodeArgs(raw, &struct{}{}); err != nil {
		return nil, err
	}
	return m.Status(ctx)
}

// HandleSetup is backup.setup.
func (m *Manager) HandleSetup(ctx context.Context, raw json.RawMessage) (any, error) {
	var a SetupArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return struct{}{}, m.Setup(ctx, a)
}

// HandleAdd is backup.add.
func (m *Manager) HandleAdd(ctx context.Context, raw json.RawMessage) (any, error) {
	var a NameArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return m.Add(ctx, a)
}

// HandleRemove is backup.remove.
func (m *Manager) HandleRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	var a RemoveArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return struct{}{}, m.Remove(ctx, a)
}

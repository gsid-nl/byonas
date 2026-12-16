// Package nextcloud sets up Nextcloud as an app: a plain compose stack in
// /opt/stacks/nextcloud with the official image, MariaDB, Redis, a cron
// container and Caddy in front for HTTPS on a port of its own (443 is
// byonas's). Its files live in datasets of their own, so they get
// snapshots, and the database's has a record size to match.
//
// After the install it is an app like any other: byonas wrote the files,
// docker compose runs them, and they run without byonas too. byonas keeps
// one thing going: the certificate in the stack's certs folder, from Let's
// Encrypt when a DNS provider is set up (package certs), else self-signed.
package nextcloud

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"text/template"
	"time"

	"github.com/gsid-nl/byonas/internal/atomicfile"
	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Name is the stack's name, and the dataset's under the chosen parent.
const Name = "nextcloud"

// Major is the Nextcloud version a new install starts on. Nextcloud goes up
// one major version at a time, so the tag pins it.
const Major = 35

// Images are pinned to a major version (MariaDB to an LTS series); an
// update pulls the newest within it.
var images = map[string]string{
	"app":   fmt.Sprintf("nextcloud:%d-apache", Major),
	"db":    "mariadb:11.8",
	"redis": "redis:8-alpine",
	"proxy": "caddy:2-alpine",
}

// www-data in the nextcloud image.
const wwwData = 33

// Stacks is what this package needs of the stacks manager.
type Stacks interface {
	Save(ctx context.Context, name, content string) error
	Start(name, action string) error
	RestartRunning(ctx context.Context, name, service string) error
	Exec(ctx context.Context, name, service, user string, args ...string) (string, error)
	Tags(ctx context.Context, repo string) ([]string, error)
}

// Certs is what this package needs of the certificate manager.
type Certs interface {
	AddApp(host, dir string) error
	App(dir string) (certs.AppStatus, bool)
}

// Manager installs Nextcloud and says how it is.
type Manager struct {
	Root   string // /opt/stacks
	Log    *slog.Logger
	Stacks Stacks
	Certs  Certs

	// The system, replaceable for tests.
	listDatasets  func(ctx context.Context) ([]zfs.Dataset, error)
	createDataset func(ctx context.Context, name string, props map[string]string) error
	destroy       func(ctx context.Context, name string, recursive bool) error
	chown         func(path string, uid, gid int) error
	portFree      func(port int) bool
	selfSigned    func(host, dir string) error
	listSnapshots func(ctx context.Context, datasets ...string) ([]zfs.Snapshot, error)
	snapshot      func(ctx context.Context, dataset, name string, recursive bool) error
	now           func() time.Time
	// watch, after an install, waits for Nextcloud to finish its own
	// install and then empties the first admin password's file.
	watch time.Duration

	mu sync.Mutex
	// pending is the major version the next update steps to, 0 none.
	pending int
	next    nextMajor
	asking  bool
	// The last answer of occ, when it came, and whether it is being asked.
	last     *Health
	healthAt time.Time
	checking bool
}

// NewManager returns the Manager for this machine.
func NewManager(log *slog.Logger, stacks Stacks, c Certs) *Manager {
	return &Manager{Root: "/opt/stacks", Log: log, Stacks: stacks, Certs: c,
		listDatasets: zfs.ListDatasets, createDataset: zfs.CreateDataset, destroy: zfs.Destroy,
		chown: os.Chown, portFree: portFree, selfSigned: certs.SelfSigned, watch: time.Hour,
		listSnapshots: zfs.ListSnapshots, snapshot: zfs.TakeSnapshot, now: time.Now}
}

func (m *Manager) dir() string { return filepath.Join(m.Root, Name) }

// InstallArgs are what the wizard asks.
type InstallArgs struct {
	// Parent is the dataset the nextcloud dataset goes in.
	Parent        string `json:"parent"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	AdminUser     string `json:"admin_user"`
	AdminPassword string `json:"admin_password"`
}

var (
	hostName  = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
	adminUser = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,63}$`)
)

// check validates a and finds the parent dataset.
func (m *Manager) check(ctx context.Context, a *InstallArgs) (zfs.Dataset, error) {
	a.Host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(a.Host), "."))
	switch {
	case !hostName.MatchString(a.Host) || len(a.Host) > 253:
		return zfs.Dataset{}, rpc.BadRequest("%q is not a host name, such as cloud.home.example.com", a.Host)
	case a.Port < 1024 || a.Port > 65535:
		return zfs.Dataset{}, rpc.BadRequest("the port must be between 1024 and 65535")
	case !adminUser.MatchString(a.AdminUser):
		return zfs.Dataset{}, rpc.BadRequest("the admin's user name: letters, digits and _ . @ -, at most 64")
	case len(a.AdminPassword) < 10 || len(a.AdminPassword) > 256:
		return zfs.Dataset{}, rpc.BadRequest("the admin's password needs at least 10 characters")
	case strings.ContainsAny(a.AdminPassword, "\x00\n\r"):
		return zfs.Dataset{}, rpc.BadRequest("the admin's password cannot have a line break")
	case !zfs.ValidDatasetName(a.Parent):
		return zfs.Dataset{}, rpc.BadRequest("invalid dataset name %q", a.Parent)
	}
	if _, err := os.Lstat(m.dir()); err == nil {
		return zfs.Dataset{}, rpc.BadRequest("%s exists already", m.dir())
	}
	list, err := m.listDatasets(ctx)
	if err != nil {
		return zfs.Dataset{}, err
	}
	i := slices.IndexFunc(list, func(d zfs.Dataset) bool { return d.Name == a.Parent })
	switch {
	case i < 0 || list[i].Type != "filesystem":
		return zfs.Dataset{}, rpc.BadRequest("no filesystem named %s", a.Parent)
	case !list[i].Mounted || !filepath.IsAbs(list[i].Mountpoint):
		return zfs.Dataset{}, rpc.BadRequest("%s is not mounted", a.Parent)
	case slices.ContainsFunc(list, func(d zfs.Dataset) bool { return d.Name == a.Parent+"/"+Name }):
		return zfs.Dataset{}, rpc.BadRequest("%s/%s exists already", a.Parent, Name)
	}
	if !m.portFree(a.Port) {
		return zfs.Dataset{}, rpc.BadRequest("port %d is in use on the NAS: pick another", a.Port)
	}
	return list[i], nil
}

// portFree says whether nothing listens on port yet.
func portFree(port int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

// Install sets Nextcloud up and starts it in the background, as an app job
// the Cloud page shows. What it made is taken away again when a step fails.
func (m *Manager) Install(ctx context.Context, a InstallArgs) (err error) {
	parent, err := m.check(ctx, &a)
	if err != nil {
		return err
	}
	base := a.Parent + "/" + Name
	mp := filepath.Join(parent.Mountpoint, Name)
	defer func() {
		if err != nil {
			m.Log.Warn("nextcloud install failed, undoing it", "err", err)
			os.RemoveAll(m.dir())
			m.destroy(context.WithoutCancel(ctx), base, true)
		}
	}()

	props := map[string]string{}
	if parent.Schedule.Value == "" || parent.Schedule.Value == "-" {
		props[zfs.ScheduleProperty] = "hourly=24,daily=14,weekly=8,monthly=6"
	}
	if err := m.createDataset(ctx, base, props); err != nil {
		return err
	}
	// InnoDB writes 16 KiB pages.
	for _, d := range []struct{ name, recordsize string }{{"html", ""}, {"data", ""}, {"db", "16K"}} {
		p := map[string]string{}
		if d.recordsize != "" {
			p["recordsize"] = d.recordsize
		}
		if err := m.createDataset(ctx, base+"/"+d.name, p); err != nil {
			return err
		}
	}
	for _, d := range []string{"html", "data"} {
		if err := m.chown(filepath.Join(mp, d), wwwData, wwwData); err != nil {
			return err
		}
	}
	if err := os.Chmod(filepath.Join(mp, "data"), 0o770); err != nil {
		return err
	}
	// The database dumps made before an update; root only.
	if err := os.Mkdir(filepath.Join(mp, "dumps"), 0o700); err != nil {
		return err
	}

	files, err := render(values{Host: a.Host, Port: a.Port, HTML: filepath.Join(mp, "html"),
		Data: filepath.Join(mp, "data"), DB: filepath.Join(mp, "db"),
		Dumps: filepath.Join(mp, "dumps"), Images: images})
	if err != nil {
		return err
	}
	dbPass, redisPass := secret(), secret()
	files[".env"] = file{0o600, fmt.Sprintf("# Nextcloud, set up by byonas; docker compose reads it. Root only.\n"+
		"NEXTCLOUD_HOST=%s\nADMIN_USER=%s\nDB_PASSWORD=%s\nREDIS_PASSWORD=%s\n", a.Host, a.AdminUser, dbPass, redisPass)}
	files["secrets/admin_password"] = file{0o600, a.AdminPassword}
	if err := os.MkdirAll(m.Root, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(m.dir(), 0o755); err != nil {
		return err
	}
	for _, d := range []string{"secrets", "certs"} {
		if err := os.Mkdir(filepath.Join(m.dir(), d), 0o700); err != nil {
			return err
		}
	}
	for _, d := range []string{"hooks", "byonas"} {
		if err := os.Mkdir(filepath.Join(m.dir(), d), 0o755); err != nil {
			return err
		}
	}
	for name, f := range files {
		if name == "compose.yaml" {
			continue // last, through the stacks manager: docker compose checks it
		}
		if err := atomicfile.Write(filepath.Join(m.dir(), name), []byte(f.content), f.mode); err != nil {
			return err
		}
	}
	certDir := filepath.Join(m.dir(), "certs")
	if err := m.selfSigned(a.Host, certDir); err != nil {
		return err
	}
	if err := m.Stacks.Save(ctx, Name, files["compose.yaml"].content); err != nil {
		return err
	}
	if err := m.Stacks.Start(Name, "up"); err != nil {
		return err
	}
	// Let's Encrypt only certifies public names; a .lan one keeps its
	// self-signed certificate.
	if certs.CheckHost(a.Host) == nil {
		if err := m.Certs.AddApp(a.Host, certDir); err != nil {
			m.Log.Warn("nextcloud certificate not added", "err", err)
		}
	}
	m.Log.Info("nextcloud installed", "dataset", base, "host", a.Host, "port", a.Port)
	go m.forgetPassword(filepath.Join(a.Parent, Name), filepath.Join(mp, "html"))
	return nil
}

// secret is a random password for the database or Redis: hex, so .env
// needs no quotes.
func secret() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// installed says whether Nextcloud finished its own install: config.php
// says so.
func installed(html string) bool {
	b, err := os.ReadFile(filepath.Join(html, "config", "config.php"))
	return err == nil && regexp.MustCompile(`'installed'\s*=>\s*true`).Match(b)
}

// forgetPassword empties the first admin password's file once Nextcloud
// has used it. The file stays: compose wants it to exist.
func (m *Manager) forgetPassword(dataset, html string) {
	file := filepath.Join(m.dir(), "secrets", "admin_password")
	for end := time.Now().Add(m.watch); time.Now().Before(end); time.Sleep(10 * time.Second) {
		if installed(html) {
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				m.Log.Warn("first nextcloud admin password not removed", "file", file, "err", err)
			} else {
				m.Log.Info("nextcloud installed itself; first admin password removed", "dataset", dataset)
			}
			return
		}
	}
	m.Log.Warn("nextcloud did not finish its install within the hour; the first admin password stays", "file", file)
}

// Status is what the Cloud page shows of Nextcloud.
type Status struct {
	// Set: byonas set Nextcloud up (its stack has byonas's .env).
	Set  bool   `json:"set"`
	Host string `json:"host,omitempty"`
	Port int    `json:"port,omitempty"`
	// Installed: Nextcloud finished its own install.
	Installed bool              `json:"installed"`
	Cert      *certs.AppStatus  `json:"cert,omitempty"`
	Datasets  []string          `json:"datasets,omitempty"`
	Images    map[string]string `json:"images"`
	// Major: the Nextcloud version the stack runs, or a new install starts
	// on; NextMajor: the next one, when it is out (0: not, or not known yet).
	Major     int `json:"major"`
	NextMajor int `json:"next_major,omitempty"`
	// Health: what occ said, once installed.
	Health *Health `json:"health,omitempty"`
	// FreePort: before the install, a port nothing listens on yet.
	FreePort int `json:"free_port,omitempty"`
}

// Status reads the stack's files; it changes nothing.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	st, err := m.status(ctx)
	if err == nil && st.Major > 0 && st.NextMajor == 0 {
		m.newerMajor(st.Major, true)
	}
	if err == nil && st.Installed {
		st.Health = m.health()
	}
	return st, err
}

// status is Status without asking anything in the background: what the
// files say, and the answers so far.
func (m *Manager) status(ctx context.Context) (Status, error) {
	st := Status{Images: images, Major: Major}
	env, err := os.ReadFile(filepath.Join(m.dir(), ".env"))
	if errors.Is(err, os.ErrNotExist) {
		for _, p := range []int{8443, 9443, 10443, 11443} {
			if m.portFree(p) {
				st.FreePort = p
				break
			}
		}
		return st, nil
	}
	if err != nil {
		return st, err
	}
	for _, line := range strings.Split(string(env), "\n") {
		if v, ok := strings.CutPrefix(line, "NEXTCLOUD_HOST="); ok {
			st.Host, st.Set = v, true
		}
	}
	if !st.Set {
		return st, nil
	}
	compose, _ := os.ReadFile(filepath.Join(m.dir(), "compose.yaml"))
	if p := regexp.MustCompile(`(?m)^\s*- "?(\d+):443"?\s*$`).FindSubmatch(compose); p != nil {
		fmt.Sscan(string(p[1]), &st.Port)
	}
	if h := regexp.MustCompile(`(?m)^\s*- (/\S+):/var/www/html\s*$`).FindSubmatch(compose); h != nil {
		st.Installed = installed(string(h[1]))
	}
	if doc, err := m.composeDoc(); err == nil {
		st.Major = major(doc)
	}
	if st.Major > 0 && m.newerMajor(st.Major, false) {
		st.NextMajor = st.Major + 1
	}
	if c, ok := m.Certs.App(filepath.Join(m.dir(), "certs")); ok {
		st.Cert = &c
	}
	return st, nil
}

// CertSaved restarts the proxy after a new certificate came, so Caddy
// loads it; a stopped stack stays stopped.
func (m *Manager) CertSaved(dir string) {
	if dir != filepath.Join(m.dir(), "certs") {
		return
	}
	if err := m.Stacks.RestartRunning(context.Background(), Name, "proxy"); err != nil {
		m.Log.Warn("nextcloud proxy not restarted for its new certificate", "err", err)
	}
}

type values struct {
	Host, HTML, Data, DB, Dumps string
	Port                        int
	Images                      map[string]string
}

type file struct {
	mode    os.FileMode
	content string
}

// render fills in the stack's files.
func render(v values) (map[string]file, error) {
	out := map[string]file{}
	for name, f := range templates {
		var b bytes.Buffer
		if err := template.Must(template.New(name).Parse(f.content)).Execute(&b, v); err != nil {
			return nil, err
		}
		out[name] = file{f.mode, b.String()}
	}
	return out, nil
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	return v, rpc.DecodeArgs(raw, &v)
}

// HandleInstall is the rpc handler for nextcloud.install.
func (m *Manager) HandleInstall(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[InstallArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Install(ctx, a)
}

// HandleStatus is the rpc handler for nextcloud.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.Status(ctx)
}

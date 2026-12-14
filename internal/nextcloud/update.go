package nextcloud

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
	"go.yaml.in/yaml/v3"
)

// Before an update (the Update button's, or a step to the next major version)
// byonasd dumps the database into the dataset and then snapshots the
// dataset with everything inside it, so both the files and a database
// that MariaDB can read on any version come back. The last few of each
// are kept. A step to the next major version is written into the compose
// file only after both worked.

// keepBackups is how many dumps and update snapshots stay.
const keepBackups = 3

var imageTag = regexp.MustCompile(`^nextcloud:(\d+)-apache$`)

// major is the Nextcloud major version the compose file runs, 0 when its
// image is not nextcloud:<major>-apache.
func major(doc *yaml.Node) int {
	if s := service(doc, "nextcloud"); s != nil {
		if img := get(s, "image"); img != nil {
			if m := imageTag.FindStringSubmatch(img.Value); m != nil {
				n, _ := strconv.Atoi(m[1])
				return n
			}
		}
	}
	return 0
}

// base finds the nextcloud dataset from the compose file: the parent of
// the folder mounted at /var/www/html.
func (m *Manager) base(ctx context.Context, doc *yaml.Node) (zfs.Dataset, error) {
	for _, v := range volumes(doc, "nextcloud") {
		src, dst, _ := strings.Cut(v, ":")
		if dst != "/var/www/html" {
			continue
		}
		list, err := m.listDatasets(ctx)
		if err != nil {
			return zfs.Dataset{}, err
		}
		dir := filepath.Dir(src)
		if i := slices.IndexFunc(list, func(d zfs.Dataset) bool { return d.Mountpoint == dir }); i >= 0 {
			return list[i], nil
		}
		return zfs.Dataset{}, fmt.Errorf("no dataset is mounted at %s", dir)
	}
	return zfs.Dataset{}, fmt.Errorf("the compose file mounts nothing at /var/www/html")
}

// BeforeAction runs ahead of a job on the nextcloud stack: before an
// update, the dump and the snapshot. Without them nothing is updated.
func (m *Manager) BeforeAction(ctx context.Context, action string, w io.Writer) error {
	m.mu.Lock()
	next := m.pending
	m.pending = 0
	m.mu.Unlock()
	if action != "update" {
		return nil
	}
	doc, err := m.composeDoc()
	if err != nil {
		return err
	}
	base, err := m.base(ctx, doc)
	if err != nil {
		return fmt.Errorf("not updated: %v", err)
	}
	changed := false
	stamp := m.now().Format("20060102-150405")
	dumps := filepath.Join(base.Mountpoint, "dumps")
	file := "nextcloud-" + stamp + ".sql.gz"
	var out string
	if !slices.Contains(volumes(doc, "db"), dumps+":/dumps") {
		// A stack from before byonas made dumps: the db container gets the
		// folder with this update, and dumps from the next one on.
		if err := os.MkdirAll(dumps, 0o700); err != nil {
			return err
		}
		addVolume(doc, "db", dumps+":/dumps")
		changed = true
	} else {
		// The password is the container's own variable; nothing of it goes
		// through byonasd.
		out, err = m.Stacks.Exec(ctx, Name, "db", "root", "bash", "-c",
			`set -o pipefail; umask 077; mariadb-dump --single-transaction --quick -unextcloud -p"$MARIADB_PASSWORD" nextcloud | gzip > /dumps/`+file)
	}
	switch {
	case changed:
		fmt.Fprintln(w, "No dump this time: the database gets a folder for them with this update.")
	case err != nil && strings.Contains(err.Error(), "is not running"):
		fmt.Fprintln(w, "The database is not running, so there is no dump: the snapshot has its files as they are.")
	case err != nil:
		os.Remove(filepath.Join(dumps, file))
		return fmt.Errorf("the database dump failed, so nothing was updated: %v", err)
	default:
		if out = strings.TrimSpace(out); out != "" {
			fmt.Fprintln(w, out)
		}
		fmt.Fprintf(w, "Database dumped to %s\n", filepath.Join(dumps, file))
		m.pruneDumps(dumps, w)
	}
	snap := "byonas-update-" + stamp
	if err := m.snapshot(ctx, base.Name, snap, true); err != nil {
		return fmt.Errorf("the snapshot failed, so nothing was updated: %v", err)
	}
	fmt.Fprintf(w, "Snapshot %s@%s taken, with the datasets inside it\n", base.Name, snap)
	m.pruneSnapshots(ctx, base.Name, w)

	if next > 0 {
		image := fmt.Sprintf("nextcloud:%d-apache", next)
		for _, svc := range []string{"nextcloud", "cron"} {
			if img := get(service(doc, svc), "image"); img != nil {
				img.Value = image
			}
		}
		changed = true
	}
	if changed {
		if err := m.saveDoc(ctx, doc); err != nil {
			return fmt.Errorf("the compose file was not changed, so nothing was updated: %v", err)
		}
	}
	if next > 0 {
		fmt.Fprintf(w, "The compose file now runs nextcloud:%d-apache; Nextcloud upgrades itself when it starts\n", next)
		m.mu.Lock()
		m.next = nextMajor{} // ask the registry again
		m.mu.Unlock()
	}
	return nil
}

// pruneDumps keeps the newest dumps.
func (m *Manager) pruneDumps(dir string, w io.Writer) {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "nextcloud-") && strings.HasSuffix(e.Name(), ".sql.gz") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for len(names) > keepBackups {
		if err := os.Remove(filepath.Join(dir, names[0])); err == nil {
			fmt.Fprintf(w, "Older dump %s removed\n", names[0])
		}
		names = names[1:]
	}
}

// pruneSnapshots keeps the newest update snapshots of the dataset.
func (m *Manager) pruneSnapshots(ctx context.Context, dataset string, w io.Writer) {
	list, err := m.listSnapshots(ctx, dataset)
	if err != nil {
		return
	}
	var names []string
	for _, s := range list {
		if s.Dataset == dataset && strings.HasPrefix(s.Snapshot, "byonas-update-") {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	for len(names) > keepBackups {
		if err := m.destroy(ctx, names[0], true); err == nil {
			fmt.Fprintf(w, "Older snapshot %s removed\n", names[0])
		}
		names = names[1:]
	}
}

// nextMajor is what the registry said about the next major version.
type nextMajor struct {
	at      time.Time
	current int
	ok      bool
}

// newerMajor says whether nextcloud:<current+1>-apache exists, as far as
// the registry answered in the last 6 hours; with ask, an older answer is
// asked again in the background. Until it answered, the answer is no.
func (m *Manager) newerMajor(current int, ask bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.next.current == current && m.now().Sub(m.next.at) < 6*time.Hour {
		return m.next.ok
	}
	if ask && !m.asking {
		m.asking = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			tags, err := m.Stacks.Tags(ctx, "nextcloud")
			m.mu.Lock()
			defer m.mu.Unlock()
			m.asking = false
			if err != nil {
				m.Log.Warn("nextcloud tags not read", "err", err)
				m.next = nextMajor{at: m.now().Add(-5 * time.Hour), current: current} // again in an hour
				return
			}
			m.next = nextMajor{at: m.now(), current: current, ok: slices.Contains(tags, fmt.Sprintf("%d-apache", current+1))}
		}()
	}
	return false
}

// StepMajor starts the step to the next major version: the update job dumps,
// snapshots, writes the new image into the compose file, pulls and starts
// it; Nextcloud upgrades itself as it starts.
func (m *Manager) StepMajor(ctx context.Context) error {
	st, err := m.status(ctx)
	if err != nil {
		return err
	}
	if !st.Set || !st.Installed {
		return rpc.BadRequest("Nextcloud is not set up yet")
	}
	if st.Major == 0 {
		return rpc.BadRequest("the compose file does not run nextcloud:<version>-apache: change the version by hand")
	}
	if st.NextMajor == 0 {
		return rpc.BadRequest("there is no Nextcloud %d yet", st.Major+1)
	}
	m.mu.Lock()
	m.pending = st.NextMajor
	m.mu.Unlock()
	if err := m.Stacks.Start(Name, "update"); err != nil {
		m.mu.Lock()
		m.pending = 0
		m.mu.Unlock()
		return err
	}
	m.Log.Info("nextcloud major update started", "from", st.Major, "to", st.NextMajor)
	return nil
}

// Health is what occ says about Nextcloud.
type Health struct {
	At int64 `json:"at"`
	// Running: the nextcloud container runs; the rest only counts then.
	Running      bool   `json:"running"`
	Version      string `json:"version,omitempty"`
	Maintenance  bool   `json:"maintenance"`
	NeedsUpgrade bool   `json:"needs_upgrade"`
	// LastCron: when the background jobs last ran (Unix seconds), 0 never.
	LastCron int64  `json:"last_cron,omitempty"`
	Error    string `json:"error,omitempty"`
}

// health returns the last answer of occ, and asks again in the background
// when it is older than a minute.
func (m *Manager) health() *Health {
	m.mu.Lock()
	defer m.mu.Unlock()
	if (m.healthAt.IsZero() || m.now().Sub(m.healthAt) > time.Minute) && !m.checking {
		m.checking = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			h := m.askHealth(ctx)
			m.mu.Lock()
			defer m.mu.Unlock()
			m.checking = false
			m.healthAt = m.now()
			m.last = h
		}()
	}
	return m.last
}

func (m *Manager) askHealth(ctx context.Context) *Health {
	h := &Health{At: m.now().Unix()}
	out, err := m.occ(ctx, "status", "--output=json")
	if err != nil {
		if !strings.Contains(err.Error(), "is not running") {
			h.Running, h.Error = true, err.Error()
		}
		return h
	}
	h.Running = true
	var st struct {
		Maintenance  bool   `json:"maintenance"`
		NeedsUpgrade bool   `json:"needsDbUpgrade"`
		Version      string `json:"versionstring"`
	}
	if i := strings.IndexByte(out, '{'); i < 0 || json.Unmarshal([]byte(out[i:strings.LastIndexByte(out, '}')+1]), &st) != nil {
		h.Error = "occ status said " + strings.TrimSpace(out)
		return h
	}
	h.Version, h.Maintenance, h.NeedsUpgrade = st.Version, st.Maintenance, st.NeedsUpgrade
	if out, err := m.occ(ctx, "config:app:get", "core", "lastcron"); err == nil {
		h.LastCron, _ = strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	}
	return h
}

// HandleMajor is the rpc handler for nextcloud.major.
func (m *Manager) HandleMajor(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return struct{}{}, m.StepMajor(ctx)
}

package nextcloud

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/zfs"
)

// forUpdate is an installed Nextcloud whose dataset tank/nextcloud is
// listed, with snapshots kept in memory and a clock that moves a minute a
// call. dump is what the db container does with the dump command.
func forUpdate(t *testing.T) (m *Manager, st *fakeStacks, snaps *[]string, dumps string) {
	t.Helper()
	m, st, _, _ = withNextcloud(t)
	base := ""
	for _, v := range volumes(mustDoc(t, m), "nextcloud") {
		if src, dst, _ := strings.Cut(v, ":"); dst == "/var/www/html" {
			base = filepath.Dir(src)
		}
	}
	dumps = filepath.Join(base, "dumps")
	m.listDatasets = func(context.Context) ([]zfs.Dataset, error) {
		return []zfs.Dataset{{Name: "tank", Mountpoint: filepath.Dir(base)}, {Name: "tank/nextcloud", Mountpoint: base}}, nil
	}
	var list []string
	m.snapshot = func(_ context.Context, dataset, name string, recursive bool) error {
		if !recursive {
			t.Error("snapshot not recursive")
		}
		list = append(list, dataset+"@"+name)
		return nil
	}
	m.listSnapshots = func(_ context.Context, ds ...string) ([]zfs.Snapshot, error) {
		var out []zfs.Snapshot
		for _, n := range list {
			d, s, _ := strings.Cut(n, "@")
			out = append(out, zfs.Snapshot{Name: n, Dataset: d, Snapshot: s})
		}
		return append(out, zfs.Snapshot{Name: "tank/nextcloud@auto-hourly", Dataset: "tank/nextcloud", Snapshot: "auto-hourly"}), nil
	}
	m.destroy = func(_ context.Context, name string, recursive bool) error {
		list = slices.DeleteFunc(list, func(n string) bool { return n == name })
		return nil
	}
	clock := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	m.now = func() time.Time { clock = clock.Add(time.Minute); return clock }
	st.exec = func(args []string) (string, error) {
		if args[0] == "bash" {
			file := args[2][strings.LastIndex(args[2], "/dumps/")+len("/dumps/"):]
			return "", os.WriteFile(filepath.Join(dumps, file), []byte("dump"), 0o600)
		}
		return "", nil
	}
	return m, st, &list, dumps
}

func TestBeforeUpdate(t *testing.T) {
	m, st, snaps, dumps := forUpdate(t)
	if !slices.Contains(volumes(mustDoc(t, m), "db"), dumps+":/dumps") {
		t.Fatal("the db service does not mount the dumps")
	}
	if fi, err := os.Stat(dumps); err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("dumps folder: %v %v", fi, err)
	}
	saved := st.saved
	var out strings.Builder
	for range 5 {
		if err := m.BeforeAction(context.Background(), "update", &out); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(dumps)
	if len(entries) != keepBackups || entries[0].Name() != "nextcloud-20261214-100300.sql.gz" {
		t.Errorf("dumps %v", entries)
	}
	if len(*snaps) != keepBackups || (*snaps)[0] != "tank/nextcloud@byonas-update-20261214-100300" {
		t.Errorf("snapshots %v", *snaps)
	}
	if st.saved != saved {
		t.Error("an update without a major step changed the compose file")
	}
	if !strings.Contains(out.String(), "Older snapshot tank/nextcloud@byonas-update-20261214-100200 removed") {
		t.Errorf("output %s", out.String())
	}
	if err := m.BeforeAction(context.Background(), "up", &out); err != nil || len(*snaps) != keepBackups || st.saved != saved {
		t.Errorf("up did more than start: %v", err)
	}
}

func TestBeforeUpdateDumpFails(t *testing.T) {
	m, st, snaps, _ := forUpdate(t)
	st.exec = func(args []string) (string, error) { return "", errors.New("mariadb-dump: Got error: 1045") }
	m.pending = 36
	saved := st.saved
	var out strings.Builder
	if err := m.BeforeAction(context.Background(), "update", &out); err == nil || !strings.Contains(err.Error(), "1045") {
		t.Fatalf("err %v", err)
	}
	if len(*snaps) != 0 || st.saved != saved || m.pending != 0 {
		t.Errorf("went on after a failed dump: %v", *snaps)
	}

	// A stopped database: no dump, the snapshot still.
	st.exec = func(args []string) (string, error) { return "", errors.New(`service "db" is not running`) }
	if err := m.BeforeAction(context.Background(), "update", &out); err != nil || len(*snaps) != 1 {
		t.Errorf("stopped database: %v %v", err, *snaps)
	}
}

func TestBeforeUpdateAddsDumps(t *testing.T) {
	m, st, snaps, dumps := forUpdate(t)
	// A stack from before the dumps.
	doc := mustDoc(t, m)
	removeVolume(doc, "db", func(v string) bool { return strings.HasSuffix(v, ":/dumps") })
	if err := m.saveDoc(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	os.Remove(dumps)
	var out strings.Builder
	if err := m.BeforeAction(context.Background(), "update", &out); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(volumes(mustDoc(t, m), "db"), dumps+":/dumps") || len(*snaps) != 1 {
		t.Errorf("volume or snapshot missing: %s", st.saved)
	}
	if _, err := os.Stat(dumps); err != nil {
		t.Error(err)
	}
}

func TestStepMajor(t *testing.T) {
	m, st, _, _ := forUpdate(t)
	ctx := context.Background()
	if err := m.StepMajor(ctx); err == nil || !strings.Contains(err.Error(), fmt.Sprint("no Nextcloud ", Major+1)) {
		t.Fatalf("stepped without a newer version: %v", err)
	}

	st.tags = []string{fmt.Sprintf("%d-apache", Major), fmt.Sprintf("%d-apache", Major+1), "latest"}
	m.newerMajor(Major, true)
	for i := 0; i < 100 && !m.newerMajor(Major, false); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if s, _ := m.status(ctx); s.Major != Major || s.NextMajor != Major+1 {
		t.Fatalf("status %d %d", s.Major, s.NextMajor)
	}
	if err := m.StepMajor(ctx); err != nil {
		t.Fatal(err)
	}
	if st.started[len(st.started)-1] != "nextcloud update" || m.pending != Major+1 {
		t.Fatalf("started %v, pending %d", st.started, m.pending)
	}
	var out strings.Builder
	if err := m.BeforeAction(ctx, "update", &out); err != nil {
		t.Fatal(err)
	}
	image := fmt.Sprintf("nextcloud:%d-apache", Major+1)
	doc := mustDoc(t, m)
	for _, svc := range []string{"nextcloud", "cron"} {
		if got := get(service(doc, svc), "image").Value; got != image {
			t.Errorf("%s runs %s", svc, got)
		}
	}
	if s, _ := m.status(ctx); s.Major != Major+1 || s.NextMajor != 0 {
		t.Errorf("after the step: %d %d", s.Major, s.NextMajor)
	}
}

func TestAskHealth(t *testing.T) {
	m, st, _, _ := setup(t)
	st.exec = func(args []string) (string, error) {
		switch args[2] {
		case "status":
			return "  - something on stderr\n" + `{"installed":true,"version":"35.0.4.1","versionstring":"35.0.4","edition":"","maintenance":false,"needsDbUpgrade":true,"productname":"Nextcloud"}` + "\n", nil
		case "config:app:get":
			return "1765706400\n", nil
		}
		return "", nil
	}
	h := m.askHealth(context.Background())
	if !h.Running || h.Version != "35.0.4" || h.Maintenance || !h.NeedsUpgrade || h.LastCron != 1765706400 || h.Error != "" {
		t.Errorf("%+v", h)
	}
	st.exec = func(args []string) (string, error) { return "", errors.New(`service "nextcloud" is not running`) }
	if h := m.askHealth(context.Background()); h.Running || h.Error != "" {
		t.Errorf("stopped: %+v", h)
	}
	st.exec = func(args []string) (string, error) { return "Nextcloud is in maintenance mode", nil }
	if h := m.askHealth(context.Background()); !h.Running || h.Error == "" {
		t.Errorf("no json: %+v", h)
	}
}

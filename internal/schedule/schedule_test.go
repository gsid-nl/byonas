package schedule

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/zfs"
)

func TestParse(t *testing.T) {
	good := map[string]string{
		"":                                       "off",
		"-":                                      "off",
		"off":                                    "off",
		"daily=14,hourly=24":                     "hourly=24,daily=14",
		" weekly=8 , monthly=12 ":                "weekly=8,monthly=12",
		"hourly=1000":                            "hourly=1000",
		"hourly=24,daily=14,weekly=8,monthly=12": "hourly=24,daily=14,weekly=8,monthly=12",
	}
	for in, want := range good {
		s, err := Parse(in)
		if err != nil || s.String() != want {
			t.Errorf("Parse(%q) = %v, %v; want %q", in, s, err, want)
		}
	}
	for _, in := range []string{"hourly", "yearly=1", "hourly=0", "hourly=-1", "hourly=1001", "hourly=x", "hourly=2,hourly=3", "on"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) accepted", in)
		}
	}
}

func TestPeriod(t *testing.T) {
	// 2026-12-31 is a Thursday in ISO week 53 of 2026; 2027-01-01 is in
	// the same ISO week but in another month.
	a := time.Date(2026, 12, 31, 23, 30, 0, 0, time.UTC)
	b := time.Date(2027, 1, 1, 0, 30, 0, 0, time.UTC)
	same := map[string]bool{"hourly": false, "daily": false, "weekly": true, "monthly": false}
	for kind, want := range same {
		if got := period(kind, a) == period(kind, b); got != want {
			t.Errorf("%s: same period = %v, want %v", kind, got, want)
		}
	}
}

var now = time.Date(2026, 12, 11, 14, 5, 0, 0, time.UTC)

func ds(name, schedule string) zfs.Dataset {
	return zfs.Dataset{Name: name, Schedule: zfs.Prop{Value: schedule}}
}

func snap(dataset, name string, at time.Time) zfs.Snapshot {
	return zfs.Snapshot{Name: dataset + "@" + name, Dataset: dataset, Snapshot: name, Created: at.Unix()}
}

func TestPlanTakesWhatIsDue(t *testing.T) {
	datasets := []zfs.Dataset{
		ds("tank", "-"),
		ds("tank/media", "hourly=24,daily=14"),
		ds("tank/media/films", "hourly=24,daily=14"), // inherited: same value
		ds("tank/off", "off"),
	}
	snaps := []zfs.Snapshot{
		// tank/media has this hour's hourly, and yesterday's daily.
		snap("tank/media", "byonas-hourly-20261211-1400", now.Add(-5*time.Minute)),
		snap("tank/media", "byonas-daily-20261210-2300", now.Add(-15*time.Hour)),
	}
	take, destroy, err := Plan(now, datasets, snaps)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"tank/media@byonas-daily-20261211-1405",
		"tank/media/films@byonas-hourly-20261211-1405",
		"tank/media/films@byonas-daily-20261211-1405",
	}
	if !slices.Equal(take, want) || len(destroy) != 0 {
		t.Fatalf("take %v, destroy %v; want take %v", take, destroy, want)
	}
}

func TestPlanPrunesOnlyItsOwn(t *testing.T) {
	var snaps []zfs.Snapshot
	// Five hourlies from earlier hours, a manual snapshot and a daily that
	// do not count for hourly.
	for i := 5; i >= 1; i-- {
		at := now.Add(-time.Duration(i) * time.Hour)
		snaps = append(snaps, snap("tank/a", "byonas-hourly-"+at.Format("20060102-1504"), at))
	}
	snaps = append(snaps,
		snap("tank/a", "manual-1", now.Add(-10*time.Hour)),
		snap("tank/a", "byonas-daily-20261211-0005", now.Add(-14*time.Hour)),
	)
	take, destroy, err := Plan(now, []zfs.Dataset{ds("tank/a", "hourly=3,daily=5")}, snaps)
	if err != nil {
		t.Fatal(err)
	}
	// One new hourly makes six; keep three: the three oldest go.
	wantDestroy := []string{snaps[0].Name, snaps[1].Name, snaps[2].Name}
	if !slices.Equal(take, []string{"tank/a@byonas-hourly-20261211-1405"}) || !slices.Equal(destroy, wantDestroy) {
		t.Fatalf("take %v, destroy %v; want destroy %v", take, destroy, wantDestroy)
	}
}

func TestPlanNothingDue(t *testing.T) {
	snaps := []zfs.Snapshot{snap("tank/a", "byonas-hourly-20261211-1400", now.Add(-time.Minute))}
	take, destroy, err := Plan(now, []zfs.Dataset{ds("tank/a", "hourly=1")}, snaps)
	if err != nil || len(take) != 0 || len(destroy) != 0 {
		t.Fatalf("take %v, destroy %v, err %v; want nothing", take, destroy, err)
	}
}

func TestPlanBadValueSkipsOnlyThatDataset(t *testing.T) {
	take, _, err := Plan(now, []zfs.Dataset{ds("tank/bad", "hourly=lots"), ds("tank/good", "daily=1")}, nil)
	if err == nil || !strings.Contains(err.Error(), "tank/bad") {
		t.Fatalf("err %v, want one naming tank/bad", err)
	}
	if !slices.Equal(take, []string{"tank/good@byonas-daily-20261211-1405"}) {
		t.Fatalf("take %v", take)
	}
}

type fakeZFS struct {
	datasets []zfs.Dataset
	snaps    []zfs.Snapshot
	takeErr  map[string]error // per pool
	did      []string
}

func (f *fakeZFS) ListDatasets(context.Context) ([]zfs.Dataset, error)   { return f.datasets, nil }
func (f *fakeZFS) ListSnapshots(context.Context) ([]zfs.Snapshot, error) { return f.snaps, nil }
func (f *fakeZFS) TakeSnapshots(_ context.Context, names []string) error {
	pool, _, _ := strings.Cut(names[0], "/")
	if err := f.takeErr[pool]; err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, n := range names {
		ds, _, _ := strings.Cut(n, "@")
		if seen[ds] {
			return errors.New("multiple snapshots of same fs not allowed") // as zfs says
		}
		seen[ds] = true
	}
	f.did = append(f.did, "take "+strings.Join(names, " "))
	return nil
}
func (f *fakeZFS) Destroy(_ context.Context, name string, recursive bool) error {
	f.did = append(f.did, "destroy "+name)
	return nil
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestRunTakesBeforePruning(t *testing.T) {
	old := now.Add(-2 * time.Hour)
	f := &fakeZFS{
		datasets: []zfs.Dataset{ds("tank/a", "hourly=1"), ds("tank/b", "hourly=1")},
		snaps:    []zfs.Snapshot{snap("tank/a", "byonas-hourly-old", old)},
	}
	if err := Run(context.Background(), quiet, f, now); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"take tank/a@byonas-hourly-20261211-1405 tank/b@byonas-hourly-20261211-1405",
		"destroy tank/a@byonas-hourly-old",
	}
	if !slices.Equal(f.did, want) {
		t.Fatalf("did %v, want %v", f.did, want)
	}
}

func TestRunOneCommandPerPoolAndKind(t *testing.T) {
	f := &fakeZFS{datasets: []zfs.Dataset{ds("tank/a", "hourly=1,daily=1"), ds("tank/b", "hourly=1")}}
	if err := Run(context.Background(), quiet, f, now); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"take tank/a@byonas-daily-20261211-1405",
		"take tank/a@byonas-hourly-20261211-1405 tank/b@byonas-hourly-20261211-1405",
	}
	if !slices.Equal(f.did, want) {
		t.Fatalf("did %v, want %v", f.did, want)
	}
}

func TestRunPrunesNothingWhenTakingFails(t *testing.T) {
	f := &fakeZFS{
		datasets: []zfs.Dataset{ds("tank/a", "hourly=1"), ds("other/b", "hourly=1")},
		snaps:    []zfs.Snapshot{snap("tank/a", "byonas-hourly-old", now.Add(-2*time.Hour))},
		takeErr:  map[string]error{"other": errors.New("pool is suspended")},
	}
	if err := Run(context.Background(), quiet, f, now); err == nil {
		t.Fatal("no error")
	}
	for _, d := range f.did {
		if strings.HasPrefix(d, "destroy") {
			t.Fatalf("pruned after a failed take: %v", f.did)
		}
	}
}

package zfs

import (
	"os"
	"testing"
)

// testdata/datasets.json and snapshots.json are real `zfs list -j
// --json-int` output from the development VM: devpool with media (zstd,
// local), media/films (quota 1 GiB, compression inherited from media),
// photos, and recursive snapshots @before of media and films.

func TestParseDatasets(t *testing.T) {
	b, err := os.ReadFile("testdata/datasets.json")
	if err != nil {
		t.Fatal(err)
	}
	list, err := parseDatasets(b)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	byName := map[string]Dataset{}
	for _, d := range list {
		names = append(names, d.Name)
		byName[d.Name] = d
	}
	want := []string{"devpool", "devpool/media", "devpool/media/films", "devpool/photos"}
	if len(names) != len(want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("names %v, want %v (parents before children)", names, want)
		}
	}
	films := byName["devpool/media/films"]
	if films.Quota != 1<<30 || films.Compression != (Prop{Value: "zstd", Source: "inherited", From: "devpool/media"}) {
		t.Fatalf("films: %+v", films)
	}
	if media := byName["devpool/media"]; media.Compression.Source != "local" || !media.Mounted || media.Mountpoint != "/devpool/media" || media.Type != "filesystem" {
		t.Fatalf("media: %+v", media)
	}
}

func TestParseSnapshots(t *testing.T) {
	b, err := os.ReadFile("testdata/snapshots.json")
	if err != nil {
		t.Fatal(err)
	}
	list, err := parseSnapshots(b)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("got %d snapshots: %+v", len(list), list)
	}
	s := list[0]
	if s.Name != "devpool/media@before" || s.Dataset != "devpool/media" || s.Snapshot != "before" || s.Created == 0 {
		t.Fatalf("first: %+v", s)
	}
}

func TestValidNames(t *testing.T) {
	for _, n := range []string{"tank", "tank/media", "tank/media/films-2024", "tank/a.b:c_d"} {
		if !ValidDatasetName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", "/tank", "tank/", "tank//a", "tank/-a", "tank/..", "tank/a b", "tank@snap", "-tank", "tank/a;rm"} {
		if ValidDatasetName(n) {
			t.Errorf("%q accepted", n)
		}
	}
	for _, n := range []string{"daily-2026-12-11", "before.upgrade", "a:b"} {
		if !ValidSnapshotName(n) {
			t.Errorf("snapshot %q refused", n)
		}
	}
	for _, n := range []string{"", "-x", "a/b", "a@b", "a b", ".."} {
		if ValidSnapshotName(n) {
			t.Errorf("snapshot %q accepted", n)
		}
	}
}

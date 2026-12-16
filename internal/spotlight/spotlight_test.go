package spotlight

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// files makes files in a new folder, each of its size in bytes; a name with a
// / at the end is a folder.
func files(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, n := range names {
		path := filepath.Join(dir, n)
		if strings.HasSuffix(n, "/") {
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, len(n)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func testWalker(t *testing.T) (*index, *walker) {
	t.Helper()
	x, err := openIndex(filepath.Join(t.TempDir(), "search #1.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.close)
	w, err := x.writer(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.close)
	return x, &walker{writer: w, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// found searches and returns the names it finds, from dir on, sorted.
func found(t *testing.T, x *index, dir, query string) []string {
	t.Helper()
	paths, err := x.search(context.Background(), dir, query, 100)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	for i, p := range paths {
		paths[i] = strings.TrimPrefix(p, dir+"/")
	}
	slices.Sort(paths)
	return paths
}

func walked(t *testing.T, w *walker, dir string) {
	t.Helper()
	if err := w.walk(dir); err != nil {
		t.Fatal(err)
	}
	if err := w.save(true); err != nil {
		t.Fatal(err)
	}
}

// The queries are as Samba 4.22 sends them, most from its own tests.
func TestSearch(t *testing.T) {
	x, w := testWalker(t)
	dir := t.TempDir()
	files(t, dir, "Jaarrapport 2026.pdf", "Résumé.docx", "foto's/Strand (1).JPG", "foto's/50% *korting*.png", "muziek/", "notes.txt", "a-b.zip", "slides.pptx",
		".hidden", ".git/config", "Mac.sparsebundle/bands/1", "Mijn foto's.photoslibrary/masters/x.jpg")
	old := time.Date(2020, 5, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(dir, "notes.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	walked(t, w, dir)
	for query, want := range map[string][]string{
		`rapport* OR content:rapport*`: {"Jaarrapport 2026.pdf"},
		`RESUME*`:                      {"Résumé.docx"},
		`re\́sume\́*`:                  {"Résumé.docx"},
		`2026\ rapport*`:               {"Jaarrapport 2026.pdf"},
		`strand\ \(1\)*`:               {"foto's/Strand (1).JPG"},
		`str*1`:                        {"foto's/Strand (1).JPG"},
		`\*korting\**`:                 {"foto's/50% *korting*.png"},
		`50\%*`:                        {"foto's/50% *korting*.png"},
		`a\-b*`:                        {"a-b.zip"},
		`hidden* OR config* OR bands* OR masters*`:                 {},
		`file.filename:*foto*`:                                     {"Mijn foto's.photoslibrary", "foto's"},
		`file.filename:foto*`:                                      {"foto's"},
		`file.filename:NOTES\.txt`:                                 {"notes.txt"},
		`file.filename:notes`:                                      {},
		`(*) AND (file.content_type:(image\/*))`:                   {"foto's/50% *korting*.png", "foto's/Strand (1).JPG"},
		`file.content_type:(image\/jpeg)`:                          {"foto's/Strand (1).JPG"},
		`file.content_type:(text\/directory)`:                      {"foto's", "muziek"},
		`file.content_type:(text\/*)`:                              {"notes.txt"},
		`((NOT file.content_type:(text\/directory))) AND (muziek)`: {},
		`file.content_type:(message\/rfc822 application\/pdf application\/vnd.oasis.opendocument.presentation image\/* text\/*)`: {
			"Jaarrapport 2026.pdf", "Résumé.docx", "foto's/50% *korting*.png", "foto's/Strand (1).JPG", "notes.txt", "slides.pptx"},
		`file.filesize:7`:                                                   {"a-b.zip"},
		`file.filesize:{7 TO 11}`:                                           {"notes.txt"},
		`file.filesize:[7 TO 11]`:                                           {"a-b.zip", "notes.txt", "slides.pptx"},
		`(file.filesize:{* TO 8}) AND ((NOT a\-b*))`:                        {},
		`file.last_modified:{* TO 2021\-01\-01T00\:00\:00Z}`:                {"notes.txt"},
		`file.last_modified:2020\-05\-01T12\:00\:00Z`:                       {"notes.txt"},
		`(notes*) AND (file.last_modified:{2026\-01\-01T00\:00\:00Z TO *})`: {},
		`meta.author:Chouka`:                                                {},
		`notes OR a\-b AND nothing`:                                         {"notes.txt"},
		`path.real:*\/foto's\/*`:                                            {"foto's/50% *korting*.png", "foto's/Strand (1).JPG"},
	} {
		if got := found(t, x, dir, query); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
	if got := found(t, x, dir+"/foto's", "*"); len(got) != 2 {
		t.Errorf("in one folder: %q", got)
	}
	if got := found(t, x, dir+"/foto", "*"); len(got) != 0 {
		t.Errorf("in a folder that is the beginning of another name: %q", got)
	}
	for _, bad := range []string{"", "(a", "a)", "a:", "file.filesize:x", "file.filesize:{1 TO 2", "file.content_type:()", "NOT ", "a\x00", strings.Repeat("(", 200) + "a"} {
		if _, err := x.search(context.Background(), dir, bad, 10); err == nil {
			t.Errorf("%q was taken for a query", bad)
		}
	}
}

// same compares the index with one that was just made.
func same(t *testing.T, x *index, w *walker, dir, when string) {
	t.Helper()
	fresh, fw := testWalker(t)
	walked(t, fw, dir)
	got, want := found(t, x, dir, "*"), found(t, fresh, dir, "*")
	if !slices.Equal(got, want) || w.files != fw.files {
		t.Errorf("%s: %d files %q, want %d files %q", when, w.files, got, fw.files, want)
	}
}

func TestWalkAgain(t *testing.T) {
	x, w := testWalker(t)
	dir := t.TempDir()
	files(t, dir, "a/b/c/1.txt", "a/2.txt", "d/3.txt", "e", "f/4.txt")
	walked(t, w, dir)
	same(t, x, w, dir, "first")

	files(t, dir, "a/b/c/new.txt", "g/h/5.txt")
	os.RemoveAll(dir + "/d")
	os.Remove(dir + "/e")
	files(t, dir, "e/now a folder.txt")
	os.RemoveAll(dir + "/f")
	files(t, dir, "f")
	os.Rename(dir+"/a/b", dir+"/moved")
	walked(t, w, dir)
	same(t, x, w, dir, "again")

	w.skip = map[string]bool{dir + "/g": true}
	os.Mkdir(dir+"/g/new", 0o755)
	walked(t, w, dir)
	if got := found(t, x, dir, "new"); slices.Contains(got, "g/new") {
		t.Errorf("walked into a mount of another machine: %q", got)
	}
	os.RemoveAll(dir)
	walked(t, w, dir)
	if w.files != 0 {
		t.Errorf("%d files left of a folder that is gone", w.files)
	}
}

func TestApply(t *testing.T) {
	x, w := testWalker(t)
	dir := t.TempDir()
	files(t, dir, "a/b/1.txt", "c.txt", "x.photoslibrary/")
	walked(t, w, dir)
	apply := func(names ...string) {
		t.Helper()
		for _, n := range names {
			if err := w.apply(filepath.Dir(filepath.Join(dir, n)), filepath.Base(n)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.save(true); err != nil {
			t.Fatal(err)
		}
		same(t, x, w, dir, fmt.Sprint(names))
	}
	files(t, dir, "new/deep/2.txt")
	// News comes in any order: what is in a new folder may be first.
	apply("new/deep/2.txt", "new/deep", "new")
	os.Rename(dir+"/a", dir+"/z")
	apply("a", "z")
	os.Remove(dir + "/c.txt")
	files(t, dir, "c.txt/now a folder", ".hidden", "x.photoslibrary/1.jpg")
	apply("c.txt", ".hidden", "x.photoslibrary/1.jpg")
	os.RemoveAll(dir + "/c.txt")
	files(t, dir, "c.txt")
	apply("c.txt", "c.txt")
	os.RemoveAll(dir + "/z")
	apply("z/b/1.txt", "z")
}

func TestServer(t *testing.T) {
	var asked []string
	paths := make([]string, 120)
	for i := range paths {
		paths[i] = fmt.Sprintf("/tank/%d", i)
	}
	s := &server{fail: func(error) {}, search: func(_ context.Context, scope, query string) ([]string, error) {
		asked = append(asked, scope+" "+query)
		if query == "bad" {
			return nil, badQuery{io.EOF}
		}
		return paths, nil
	}}
	ask := func(from int, query string, samba bool) (int, answer) {
		// The body as Samba 4.22.11 writes it.
		body := fmt.Sprintf(`{"from": %d, "size": 50, "_source": ["path.real"], "query": {"bool": {"filter": [ {"prefix": {"path.real": "/tank/"}} ],
			"must": [ {"query_string": {"query": "%s", "fields": ["file.filename", "content"]}} ]}}}`, from, query)
		r := httptest.NewRequest(http.MethodPost, "/_all/_search", strings.NewReader(body))
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), allowedKey{}, samba)))
		var a answer
		json.Unmarshal(w.Body.Bytes(), &a)
		return w.Code, a
	}
	var got []string
	for _, from := range []int{0, 50, 100} {
		code, a := ask(from, "x*", true)
		if code != 200 || a.Hits.Total.Value != 120 {
			t.Fatalf("from %d: %d, total %d", from, code, a.Hits.Total.Value)
		}
		for _, h := range a.Hits.Hits {
			got = append(got, h.Source.Path.Real)
		}
	}
	if !slices.Equal(got, paths) || !slices.Equal(asked, []string{"/tank x*"}) {
		t.Errorf("%d files from searches %q", len(got), asked)
	}
	paths = paths[:1]
	if _, a := ask(0, "x*", true); a.Hits.Total.Value != 1 {
		t.Errorf("the same search again finds what it found before: %d", a.Hits.Total.Value)
	}
	if code, _ := ask(0, "bad", true); code != 400 {
		t.Errorf("a bad query: %d", code)
	}
	if code, _ := ask(0, "x*", false); code != 403 {
		t.Errorf("not from Samba: %d", code)
	}
}

// This test is not Samba, so it may not search.
func TestNotSamba(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	them, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer them.Close()
	if socketOf("/proc/net/tcp", c.LocalAddr().(*net.TCPAddr).Port, ln.Addr().(*net.TCPAddr).Port) == "" {
		t.Error("the connection is not found")
	}
	if fromSamba(them) {
		t.Error("the test passes for Samba")
	}
}

func TestParseNews(t *testing.T) {
	event := func(mask uint64, records ...[]byte) []byte {
		b := bytes.Join(records, nil)
		head := make([]byte, 24)
		binary.NativeEndian.PutUint32(head, uint32(24+len(b)))
		head[4] = 3
		binary.NativeEndian.PutUint16(head[6:], 24)
		binary.NativeEndian.PutUint64(head[8:], mask)
		return append(head, b...)
	}
	record := func(name string) []byte {
		b := []byte{unix.FAN_EVENT_INFO_TYPE_DFID_NAME, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8, 4, 0, 0, 0, 9, 0, 0, 0, 'h', 'n', 'd', 'l'}
		b = append(b, name...)
		b = append(b, make([]byte, 4-len(name)%4)...)
		binary.NativeEndian.PutUint16(b[2:], uint16(len(b)))
		return b
	}
	b := append(event(unix.FAN_CREATE, record("a.txt")), event(unix.FAN_DELETE, record("."))...)
	b = append(b, event(unix.FAN_CREATE, record("b"))...)
	list, lost := parseNews(b)
	want := func(name string) change {
		return change{fs: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}, kind: 9, handle: "hndl", name: name}
	}
	if lost || !reflect.DeepEqual(list, []change{want("a.txt"), want("b")}) {
		t.Errorf("%+v, lost %v", list, lost)
	}
	if _, lost := parseNews(event(unix.FAN_Q_OVERFLOW)); !lost {
		t.Error("a full queue is not noticed")
	}
	if _, lost := parseNews(b[:40]); !lost {
		t.Error("half an event is not noticed")
	}
}

func TestHolding(t *testing.T) {
	all := parseMounts(`22 1 8:1 / / rw shared:1 - ext4 /dev/sda1 rw
30 22 0:40 / /tank rw - zfs tank rw
31 30 0:41 / /tank/media rw - zfs tank/media rw
32 31 0:42 / /tank/media/with\040space rw - zfs tank/media/with\040space rw
33 31 0:50 / /tank/media/other rw - nfs4 nas2:/x rw
34 22 0:60 / /tank/media2 rw - zfs tank/media2 rw
garbage
`)
	points := func(tops ...string) (list []string) {
		for _, m := range holding(all, tops) {
			list = append(list, m.point)
		}
		return list
	}
	if got, want := points("/tank/media"), []string{"/tank/media", "/tank/media/with space", "/tank/media/other"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
	if got, want := points("/srv/a", "/tank/media/films"), []string{"/", "/tank/media"}; !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

func TestSearchIn(t *testing.T) {
	x, w := testWalker(t)
	dir := t.TempDir()
	files(t, dir, "real/sub/a.txt")
	os.Symlink(dir+"/real", dir+"/share")
	walked(t, w, dir+"/real")
	tops := []top{{path: dir + "/share", real: dir + "/real"}}
	if got, err := searchIn(context.Background(), x, tops, dir+"/share/sub", "a"); err != nil || !slices.Equal(got, []string{dir + "/share/sub/a.txt"}) {
		t.Errorf("through a link: %q, %v", got, err)
	}
	if got, err := searchIn(context.Background(), x, tops, dir+"/real", "a"); err != nil || len(got) != 0 {
		t.Errorf("outside the shares: %q, %v", got, err)
	}
}

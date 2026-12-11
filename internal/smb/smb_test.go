package smb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// debian is the shape of Debian 13's smb.conf, shortened.
const debian = `#======================= Global Settings =======================
[global]
   workgroup = WORKGROUP
   server role = standalone server
   map to guest = bad user

#======================= Share Definitions =======================

[homes]
   comment = Home Directories
   browseable = no
   read only = yes
   valid users = %S

[printers]
   comment = All Printers
   path = /var/tmp
   printable = yes
`

func TestShareReading(t *testing.T) {
	conf := debian + `
[Media]
   comment = Films and series
   path = /tank/media
   valid users = guido, @family
   read only = no
   browseable = yes

[hand]
   path = /tank/hand
   # someone wrote this
   writable = yes

[other]
   Path = /tank/other
   Writeable = yes
   force group = family

[twice]
   path = /tank/a
   read only = no
   writable = yes

[plain]
   directory = /tank/plain
`
	secs := parse(strings.Split(conf, "\n"))
	got := map[string]Share{}
	for _, s := range secs {
		got[s.name] = s.share()
	}
	media := got["Media"]
	want := Share{Name: "Media", Path: "/tank/media", Comment: "Films and series", Users: []string{"guido", "@family"}, ReadOnly: false, Browseable: true, Editable: true, Line: media.Line}
	if !reflect.DeepEqual(media, want) {
		t.Errorf("Media = %+v, want %+v", media, want)
	}
	plain := got["plain"]
	if !plain.Editable || plain.Path != "/tank/plain" || !plain.ReadOnly || !plain.Browseable {
		t.Errorf("plain = %+v: directory is path, read only and browseable default to yes", plain)
	}
	for name, why := range map[string]string{
		"homes":    "home folder",
		"printers": "printers",
		"hand":     "comments",
		"other":    "force group",
		"twice":    "twice",
	} {
		if s := got[name]; s.Editable || !strings.Contains(s.Why, why) {
			t.Errorf("%s: editable %v, why %q; want read-only because of %q", name, s.Editable, s.Why, why)
		}
	}
	if got["other"].ReadOnly {
		t.Error("other: Writeable = yes is not read only")
	}
}

func TestFormatReadsBack(t *testing.T) {
	for _, sh := range []Share{
		{Name: "Media files", Path: "/tank/media", Comment: "Films", Users: []string{"a", "@b"}, ReadOnly: true, Browseable: false},
		{Name: "x", Path: "/tank/x", Users: []string{}, ReadOnly: false, Browseable: true},
	} {
		secs := parse(format(sh))
		got := secs[0].share()
		sh.Editable, sh.Line = true, 1
		if !reflect.DeepEqual(got, sh) {
			t.Errorf("read back %+v, want %+v", got, sh)
		}
	}
}

func TestReplaceKeepsTheRest(t *testing.T) {
	lines := strings.Split(strings.TrimSuffix(debian, "\n"), "\n")
	secs := parse(lines)
	add := format(Share{Name: "a", Path: "/tank/a", Browseable: true})

	added := replace(lines, secs, -1, add)
	if want := append(append(slices.Clone(lines), ""), add...); !slices.Equal(added, want) {
		t.Fatalf("append:\n%s", strings.Join(added, "\n"))
	}
	// Removing the new section gives the file back as it was.
	s := parse(added)
	if back := replace(added, s, len(s)-1, nil); !slices.Equal(back, lines) {
		t.Errorf("remove:\n%s", strings.Join(back, "\n"))
	}
	// Blank lines at the end of the file stay at the end, and come back.
	blank := append(slices.Clone(lines), "")
	added = replace(blank, parse(blank), -1, add)
	if want := append(append(append(slices.Clone(lines), ""), add...), ""); !slices.Equal(added, want) {
		t.Errorf("append before a blank end:\n%s", strings.Join(added, "\n"))
	}
	if s := parse(added); !slices.Equal(replace(added, s, len(s)-1, nil), blank) {
		t.Errorf("remove before a blank end:\n%s", strings.Join(replace(added, s, len(s)-1, nil), "\n"))
	}
	// Removing [homes] keeps the comment line above it, and [printers].
	i := slices.IndexFunc(secs, func(s section) bool { return s.name == "homes" })
	out := strings.Join(replace(lines, secs, i, nil), "\n")
	if strings.Contains(out, "[homes]") || !strings.Contains(out, "Share Definitions ====") || !strings.Contains(out, "[printers]\n   comment = All Printers") {
		t.Errorf("remove homes:\n%s", out)
	}
	// Changing a section in the middle leaves the lines around it.
	repl := []string{"[homes]", "   path = /x"}
	out = strings.Join(replace(lines, secs, i, repl), "\n")
	if !strings.Contains(out, "=====\n\n[homes]\n   path = /x\n\n[printers]") {
		t.Errorf("replace homes:\n%s", out)
	}
}

type fakeRun struct {
	calls    []string
	stdin    []string
	testparm error
	pdbedit  string
}

func (f *fakeRun) run(_ context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, name+" "+strings.Join(args, " "))
	f.stdin = append(f.stdin, string(stdin))
	switch name {
	case "testparm":
		if f.testparm != nil {
			return []byte("Load smb config files from x\nError loading services."), f.testparm
		}
	case "pdbedit":
		return []byte(f.pdbedit), nil
	case "systemctl":
		return []byte("active\n"), nil
	}
	return nil, nil
}

func newTest(t *testing.T) (*Manager, *fakeRun, string) {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, "smb.conf")
	if err := os.WriteFile(conf, []byte(debian), 0o644); err != nil {
		t.Fatal(err)
	}
	passwd := filepath.Join(dir, "passwd")
	os.WriteFile(passwd, []byte("root:x:0:0:root:/root:/bin/bash\nguido:x:1000:1000:Guido Smit,,,:/home/guido:/bin/bash\nnobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\nanna:x:1001:1001::/home/anna:/bin/bash\n"), 0o644)
	f := &fakeRun{}
	m := &Manager{File: conf, Passwd: passwd, Testparm: conf, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), run: f.run}
	return m, f, conf
}

func call(t *testing.T, h func(context.Context, json.RawMessage) (any, error), args any) error {
	t.Helper()
	raw, _ := json.Marshal(args)
	_, err := h(context.Background(), raw)
	return err
}

func TestSetChecksAndWrites(t *testing.T) {
	m, f, conf := newTest(t)
	folder := t.TempDir()
	set := SetArgs{New: true, Name: "Media", Path: folder, Users: []string{"guido"}, Browseable: true}
	if err := call(t, m.HandleSet, set); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(conf)
	if want := debian + "\n[Media]\n   path = " + folder + "\n   valid users = guido\n   read only = no\n   browseable = yes\n"; string(b) != want {
		t.Errorf("file:\n%s", b)
	}
	if !slices.Contains(f.calls, "smbcontrol smbd reload-config") {
		t.Errorf("calls %v: smbd should reload", f.calls)
	}
	for name, a := range map[string]SetArgs{
		"new with a name in use": {New: true, Name: "media", Path: folder},
		"edit of homes":          {Name: "homes", Path: folder},
		"edit of a missing one":  {Name: "nope", Path: folder},
		"global":                 {New: true, Name: "Global", Path: folder},
		"bad name":               {New: true, Name: "a]b", Path: folder},
		"system folder":          {New: true, Name: "etc", Path: "/etc"},
		"bad user":               {New: true, Name: "x", Path: folder, Users: []string{"a b"}},
		"percent":                {New: true, Name: "x", Path: folder, Comment: "%u"},
	} {
		if err := call(t, m.HandleSet, a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// testparm refuses: the file stays as it was.
	f.testparm = errors.New("exit status 1")
	if err := call(t, m.HandleSet, SetArgs{Name: "Media", Path: folder, ReadOnly: true}); err == nil || !strings.Contains(err.Error(), "Error loading services") {
		t.Errorf("testparm refusal: %v", err)
	}
	if after, _ := os.ReadFile(conf); string(after) != string(b) {
		t.Errorf("file changed after a refusal:\n%s", after)
	}
	f.testparm = nil
	if err := call(t, m.HandleDelete, NameArgs{Name: "Media"}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(conf); string(after) != debian {
		t.Errorf("after delete:\n%s", after)
	}
}

func TestUsers(t *testing.T) {
	m, f, _ := newTest(t)
	f.pdbedit = "Unix username:        guido\nAccount Flags:        [U          ]\n---------------\nUnix username:        backup\nAccount Flags:        [DU         ]\n"
	list, err := m.users(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []User{{Name: "guido", FullName: "Guido Smit", Samba: true}, {Name: "anna"}, {Name: "backup", Samba: true, Disabled: true}}
	if !reflect.DeepEqual(list, want) {
		t.Errorf("users = %+v, want %+v", list, want)
	}
	if err := call(t, m.HandlePassword, PasswordArgs{User: "anna", Password: "correct horse"}); err != nil {
		t.Fatal(err)
	}
	i := slices.Index(f.calls, "smbpasswd -s -a anna")
	if i < 0 || f.stdin[i] != "correct horse\ncorrect horse\n" || !slices.Contains(f.calls, "smbpasswd -e anna") {
		t.Errorf("calls %v", f.calls)
	}
	for name, a := range map[string]PasswordArgs{
		"root":       {User: "root", Password: "long enough"},
		"nobody":     {User: "nobody", Password: "long enough"},
		"short":      {User: "anna", Password: "short"},
		"line break": {User: "anna", Password: "long\nenough"},
	} {
		if err := call(t, m.HandlePassword, a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := call(t, m.HandleUnuser, UserArgs{User: "anna"}); err == nil {
		t.Error("anna has no Samba password in pdbedit, yet removing it was accepted")
	}
	if err := call(t, m.HandleUnuser, UserArgs{User: "backup"}); err != nil || !slices.Contains(f.calls, "smbpasswd -x backup") {
		t.Errorf("unuser backup: %v %v", err, f.calls)
	}
}

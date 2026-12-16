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

[masks]
   path = /tank/m
   force group = family
   create mask = 0644
   directory mask = 0775

[fruit]
   path = /tank/f
   vfs objects = fruit streams_xattr
   fruit:time machine = yes

[shared]
   path = /tank/s
   Force Group = users
   create mask = 664
   directory mask = 0775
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
		"masks":    "create mask = 0644",
		"fruit":    "vfs objects",
	} {
		if s := got[name]; s.Editable || !strings.Contains(s.Why, why) {
			t.Errorf("%s: editable %v, why %q; want read-only because of %q", name, s.Editable, s.Why, why)
		}
	}
	if sh := got["shared"]; !sh.Editable || sh.Group != "users" {
		t.Errorf("shared = %+v: force group with byonas's masks, written by hand", sh)
	}
	if got["other"].ReadOnly {
		t.Error("other: Writeable = yes is not read only")
	}
}

func TestFormatReadsBack(t *testing.T) {
	for _, sh := range []Share{
		{Name: "Media files", Path: "/tank/media", Comment: "Films", Users: []string{"a", "@b"}, ReadOnly: true, Browseable: false},
		{Name: "x", Path: "/tank/x", Users: []string{}, ReadOnly: false, Browseable: true},
		{Name: "Shared", Path: "/tank/shared", Users: []string{"@family"}, Browseable: true, Group: "family"},
		{Name: "Backup", Path: "/tank/tm", Users: []string{"guido"}, Browseable: true, TimeMachine: true, TimeMachineMax: "500G"},
		{Name: "Backup2", Path: "/tank/tm2", Users: []string{}, TimeMachine: true},
		{Name: "Search", Path: "/tank/s", Users: []string{}, Group: "family", Spotlight: true},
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
	os.WriteFile(filepath.Join(dir, "group"), []byte("root:x:0:\nusers:x:100:\nguido:x:1000:\nfamily:x:1005:anna\n"), 0o644)
	os.WriteFile(passwd, []byte("root:x:0:0:root:/root:/bin/bash\nguido:x:1000:1000:Guido Smit,,,:/home/guido:/bin/bash\nnobody:x:65534:65534:nobody:/nonexistent:/usr/sbin/nologin\nanna:x:1001:1001::/home/anna:/bin/bash\n"), 0o644)
	f := &fakeRun{}
	m := &Manager{File: conf, Passwd: passwd, Testparm: conf, GroupFile: filepath.Join(dir, "group"), Fruit: filepath.Join(dir, "fruit*.so"), Log: slog.New(slog.NewTextHandler(io.Discard, nil)), run: f.run}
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

func TestGroupAndTimeMachine(t *testing.T) {
	m, _, conf := newTest(t)
	groups, err := m.groups()
	if err != nil {
		t.Fatal(err)
	}
	want := []Group{{Name: "users", Members: []string{}}, {Name: "family", Members: []string{"anna"}}}
	if !reflect.DeepEqual(groups, want) {
		t.Errorf("groups = %+v, want %+v", groups, want)
	}
	folder := t.TempDir()
	for name, a := range map[string]SetArgs{
		"group root":           {New: true, Name: "a", Path: folder, Group: "root"},
		"private group":        {New: true, Name: "a", Path: folder, Group: "guido"},
		"no such group":        {New: true, Name: "a", Path: folder, Group: "nope"},
		"no fruit module":      {New: true, Name: "a", Path: folder, TimeMachine: true},
		"read-only backups":    {New: true, Name: "a", Path: folder, TimeMachine: true, ReadOnly: true},
		"size, no TimeMachine": {New: true, Name: "a", Path: folder, TimeMachineMax: "500G"},
	} {
		if err := call(t, m.HandleSet, a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	os.WriteFile(filepath.Join(filepath.Dir(conf), "fruit.so"), nil, 0o644)
	if err := call(t, m.HandleSet, SetArgs{New: true, Name: "Macs", Path: folder, TimeMachine: true, TimeMachineMax: "1T", Group: "family"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(conf)
	if !strings.HasSuffix(string(b), "force group = family\n   create mask = 0664\n   directory mask = 0775\n   vfs objects = catia fruit streams_xattr\n   fruit:time machine = yes\n   fruit:time machine max size = 1T\n") {
		t.Errorf("file:\n%s", b)
	}
	if err := call(t, m.HandleSet, SetArgs{New: true, Name: "b", Path: folder, TimeMachine: true, TimeMachineMax: "lots"}); err == nil {
		t.Error("a size of lots was accepted")
	}
}

// Spotlight search takes settings in the share and two in [global], which go
// again with the last share that needs them.
func TestSpotlight(t *testing.T) {
	m, f, conf := newTest(t)
	m.Proc = t.TempDir()
	for pid, name := range map[string]string{"12": "smbd", "34": "rpcd_mdssvc"} {
		os.Mkdir(filepath.Join(m.Proc, pid), 0o755)
		os.WriteFile(filepath.Join(m.Proc, pid, "comm"), []byte(name+"\n"), 0o644)
	}
	folder := t.TempDir()
	a := SetArgs{New: true, Name: "Docs", Path: folder, Browseable: true, Spotlight: true}
	if err := call(t, m.HandleSet, a); err == nil {
		t.Error("accepted without Samba's search")
	}
	m.Mappings = conf
	changed := 0
	m.Changed = func() { changed++ }
	for _, name := range []string{"Docs", "More"} {
		a.Name = name
		if err := call(t, m.HandleSet, a); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(conf)
	if !strings.Contains(string(b), "map to guest = bad user\n   elasticsearch:ignore unknown attribute = yes\n   elasticsearch:ignore unknown type = yes\n\n#===") ||
		strings.Count(string(b), "ignore unknown type") != 1 ||
		!strings.Contains(string(b), "[Docs]\n   path = "+folder+"\n   read only = no\n   browseable = yes\n   spotlight = yes\n   spotlight backend = elasticsearch\n") {
		t.Errorf("file:\n%s", b)
	}
	if got, err := m.SearchFolders(); err != nil || !slices.Equal(got, []string{folder, folder}) {
		t.Errorf("folders to search: %q, %v", got, err)
	}
	for _, name := range []string{"Docs", "More"} {
		if err := call(t, m.HandleDelete, NameArgs{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(conf); string(b) != debian {
		t.Errorf("not as it was:\n%s", b)
	}
	renewed := 0
	for _, c := range f.calls {
		if strings.HasSuffix(c, " shutdown") {
			renewed++
		}
	}
	if renewed != 4 || !slices.Contains(f.calls, "smbcontrol 34 shutdown") {
		t.Errorf("Samba's search process heard of %d changes, want 4: %q", renewed, f.calls)
	}
	if changed != 4 {
		t.Errorf("the index heard of %d changes, want 4", changed)
	}
	a.TimeMachine = true
	if err := call(t, m.HandleSet, a); err == nil {
		t.Error("accepted on a Time Machine share")
	}
	// Someone's own Elasticsearch is none of byonas's business.
	own := parse(strings.Split("[x]\n path = /x\n spotlight = yes\n spotlight backend = elasticsearch\n elasticsearch:address = 10.0.0.2", "\n"))[0].share()
	if own.Spotlight || own.Editable {
		t.Errorf("%+v", own)
	}
}

// TestAccounts: byonas makes accounts for the shares only, removes only
// those, and keeps groups that a share or an account still needs.
func TestAccounts(t *testing.T) {
	m, f, conf := newTest(t)
	ctx := context.Background()
	changes := func() (out []string) {
		for _, c := range f.calls {
			if !strings.HasPrefix(c, "pdbedit ") && !strings.HasPrefix(c, "systemctl ") {
				out = append(out, c)
			}
		}
		return out
	}
	for name, a := range map[string]AccountArgs{
		"capitals":      {Name: "Kees", Password: "longenough"},
		"exists":        {Name: "anna", Password: "longenough"},
		"a group":       {Name: "family", Password: "longenough"},
		"short":         {Name: "kees", Password: "short"},
		"unknown group": {Name: "kees", Password: "longenough", Groups: []string{"nope"}},
		"own group":     {Name: "kees", Password: "longenough", Groups: []string{"guido"}},
		"comma":         {Name: "kees", FullName: "Kees, de", Password: "longenough"},
	} {
		if err := m.AddAccount(ctx, a); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(changes()) != 0 {
		t.Fatalf("calls on refused accounts: %q", f.calls)
	}
	if err := m.AddAccount(ctx, AccountArgs{Name: "kees", FullName: "Kees de Vries", Password: "longenough", Groups: []string{"family"}}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"adduser --disabled-login --no-create-home --home /nonexistent --shell /usr/sbin/nologin --comment Kees de Vries kees",
		"smbpasswd -s -a kees",
		"adduser kees family",
	}
	if !slices.Equal(changes(), want) || !slices.Contains(f.stdin, "longenough\nlongenough\n") {
		t.Errorf("calls %q", f.calls)
	}

	// kees now exists, for the shares only, and a share names him and
	// the family.
	b, _ := os.ReadFile(m.Passwd)
	os.WriteFile(m.Passwd, append(b, "kees:x:1002:1002:Kees de Vries:/nonexistent:/usr/sbin/nologin\n"...), 0o644)
	c, _ := os.ReadFile(conf)
	os.WriteFile(conf, append(c, "\n[photos]\n\tpath = /srv\n\tvalid users = kees @family\n"...), 0o644)
	st, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(st.Users, func(u User) bool { return u.Name == "kees" })
	if i < 0 || !st.Users[i].ShareOnly || st.Users[0].ShareOnly {
		t.Errorf("users %+v", st.Users)
	}
	f.calls = nil
	if err := m.DeleteAccount(ctx, "guido"); err == nil || !strings.Contains(err.Error(), "can log in") {
		t.Errorf("deleted an account that logs in: %v", err)
	}
	if err := m.DeleteAccount(ctx, "kees"); err == nil || !strings.Contains(err.Error(), "photos") {
		t.Errorf("deleted an account a share names: %v", err)
	}
	if err := m.DeleteGroup(ctx, "family"); err == nil || !strings.Contains(err.Error(), "photos") {
		t.Errorf("deleted a group a share uses: %v", err)
	}
	if err := m.DeleteGroup(ctx, "users"); err == nil {
		t.Error("deleted users")
	}
	if len(changes()) != 0 {
		t.Fatalf("calls on refused deletes: %q", f.calls)
	}
	os.WriteFile(conf, c, 0o644)
	if err := m.DeleteAccount(ctx, "kees"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetMembers(ctx, GroupArgs{Name: "family", Members: []string{"guido"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.AddGroup(ctx, GroupArgs{Name: "friends", Members: []string{"anna"}}); err != nil {
		t.Fatal(err)
	}
	if err := m.DeleteGroup(ctx, "family"); err != nil {
		t.Fatal(err)
	}
	want = []string{"deluser kees", "adduser guido family", "deluser anna family", "addgroup friends", "adduser anna friends", "delgroup family"}
	if !slices.Equal(changes(), want) {
		t.Errorf("calls %q", f.calls)
	}
}

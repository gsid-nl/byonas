package shares

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
)

const exports = `# /etc/exports: the access control list for filesystems which may be exported
#		to NFS clients.  See exports(5).
#
/srv/media 192.168.1.0/24(rw,sync,no_subtree_check) laptop.lan(ro)
"/srv/old photos" *(ro,all_squash,anonuid=1000,anongid=1000)

/srv/weird -ro host1 host2
/srv/long 10.0.0.1(rw) \
    10.0.0.2(rw)
/srv/commented 10.0.0.3(rw) # the printer
`

func TestParse(t *testing.T) {
	es := parse("/etc/exports", strings.Split(strings.TrimSuffix(exports, "\n"), "\n"))
	var got []string
	for _, e := range es {
		var cs []string
		for _, c := range e.Clients {
			cs = append(cs, c.Host+"="+c.Access+","+c.Writes+","+c.Squash+","+strings.Join(c.Other, "+"))
		}
		got = append(got, strings.Join([]string{e.Path, strings.Join(cs, " "), e.Why}, " | "))
	}
	want := []string{
		"/srv/media | 192.168.1.0/24=rw,sync,root_squash,no_subtree_check laptop.lan=ro,sync,root_squash, | ",
		"/srv/old photos | *=ro,sync,all_squash,anonuid=1000+anongid=1000 | ",
		`/srv/weird | -ro=ro,sync,root_squash, host1=ro,sync,root_squash, host2=ro,sync,root_squash, | byonas does not know "-ro"`,
		"/srv/long | 10.0.0.1=rw,sync,root_squash, 10.0.0.2=rw,sync,root_squash, | written over several lines",
		"/srv/commented | 10.0.0.3=rw,sync,root_squash, | has a comment on the same line",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if es[0].Line != 4 || es[3].first != 7 || es[3].last != 8 {
		t.Errorf("lines: %+v", es[3])
	}
}

func TestFormat(t *testing.T) {
	got := formatLine("/srv/old photos", []Client{
		{Host: "*", Access: "ro", Writes: "sync", Squash: "all_squash", Other: []string{"anonuid=1000"}},
		{Host: "10.0.0.0/8", Access: "rw", Writes: "async", Squash: "no_root_squash", Other: []string{"subtree_check"}},
	})
	want := `"/srv/old photos" *(ro,sync,all_squash,anonuid=1000,no_subtree_check) 10.0.0.0/8(rw,async,no_root_squash,subtree_check)`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// What byonas writes, it reads back as it was.
	c, ok := parseClient(fields(got)[2])
	if !ok || c.Host != "10.0.0.0/8" || c.Access != "rw" || c.Writes != "async" || c.Squash != "no_root_squash" {
		t.Errorf("read back: %+v %v", c, ok)
	}
}

// manager has the exports above in a temp dir, a share folder that exists,
// and an exportfs that fails when told to.
func manager(t *testing.T) (*Manager, string, *[]string, *bool) {
	dir := t.TempDir()
	file := filepath.Join(dir, "exports")
	os.WriteFile(file, []byte(exports), 0o640)
	os.MkdirAll(filepath.Join(dir, "exports.d"), 0o755)
	os.WriteFile(filepath.Join(dir, "exports.d", "zfs.exports"), []byte("/tank/zfsshared *(rw)\n"), 0o644)
	share := filepath.Join(dir, "share")
	os.Mkdir(share, 0o755)
	calls := &[]string{}
	fail := new(bool)
	m := &Manager{File: file, Dir: filepath.Join(dir, "exports.d"), Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		run: func(_ context.Context, name string, args ...string) ([]byte, error) {
			*calls = append(*calls, name+" "+strings.Join(args, " "))
			switch {
			case name == "exportfs" && args[0] == "-ra" && *fail:
				*fail = false // the restore succeeds
				return []byte("exportfs: Failed to stat /nope"), errors.New("exit status 1")
			case name == "exportfs" && args[0] == "-s":
				return []byte("/srv/media  192.168.1.0/24(sync,wdelay,hide,no_subtree_check,sec=sys,rw,secure,root_squash,no_all_squash)\n"), nil
			case name == "systemctl":
				return []byte("active\n"), nil
			}
			return nil, nil
		}}
	return m, share, calls, fail
}

func call(t *testing.T, h func(context.Context, json.RawMessage) (any, error), args any) error {
	t.Helper()
	b, _ := json.Marshal(args)
	_, err := h(context.Background(), b)
	return err
}

func TestSetAndDelete(t *testing.T) {
	m, share, calls, fail := manager(t)
	rw := Client{Host: "192.168.1.0/24", Access: "rw", Writes: "sync", Squash: "root_squash"}

	if err := call(t, m.HandleSet, SetArgs{Path: share, Clients: []Client{rw}}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(m.File)
	if !strings.HasSuffix(string(b), "/srv/commented 10.0.0.3(rw) # the printer\n"+share+" 192.168.1.0/24(rw,sync,root_squash,no_subtree_check)\n") ||
		!strings.HasPrefix(string(b), exports) {
		t.Fatalf("after adding:\n%s", b)
	}
	if fi, _ := os.Stat(m.File); fi.Mode().Perm() != 0o640 {
		t.Errorf("mode %v", fi.Mode())
	}

	// Change an existing line: only that line changes.
	ro := Client{Host: "*", Access: "ro", Writes: "sync", Squash: "all_squash"}
	if err := call(t, m.HandleSet, SetArgs{Path: share, Clients: []Client{rw, ro}}); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(m.File)
	if strings.Count(string(b), share) != 1 || !strings.Contains(string(b), share+" 192.168.1.0/24(rw,sync,root_squash,no_subtree_check) *(ro,sync,all_squash,no_subtree_check)\n") {
		t.Fatalf("after changing:\n%s", b)
	}

	// exportfs refuses: the old file comes back.
	before := string(b)
	*fail = true
	err := call(t, m.HandleSet, SetArgs{Path: share, Clients: []Client{ro}})
	var e *rpc.Error
	if !errors.As(err, &e) || !strings.Contains(e.Message, "Failed to stat") {
		t.Fatalf("refused: %v", err)
	}
	if b, _ = os.ReadFile(m.File); string(b) != before {
		t.Fatalf("not restored:\n%s", b)
	}

	if err := call(t, m.HandleDelete, PathArgs{Path: share}); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(m.File); string(b) != exports {
		t.Fatalf("after removing:\n%s", b)
	}
	if n := strings.Count(strings.Join(*calls, ";"), "exportfs -ra"); n != 5 {
		t.Errorf("exportfs -ra ran %d times: %v", n, *calls)
	}
}

func TestRefused(t *testing.T) {
	m, share, _, _ := manager(t)
	ok := Client{Host: "10.0.0.0/8", Access: "rw", Writes: "sync", Squash: "root_squash"}
	for name, args := range map[string]SetArgs{
		"relative path":      {Path: "srv", Clients: []Client{ok}},
		"root":               {Path: "/", Clients: []Client{ok}},
		"etc":                {Path: "/etc/ssl", Clients: []Client{ok}},
		"missing folder":     {Path: share + "/nope", Clients: []Client{ok}},
		"unclean path":       {Path: share + "/../share", Clients: []Client{ok}},
		"no clients":         {Path: share, Clients: nil},
		"bad host":           {Path: share, Clients: []Client{{Host: "a b", Access: "rw", Writes: "sync", Squash: "root_squash"}}},
		"options as a host":  {Path: share, Clients: []Client{{Host: "-rw", Access: "ro", Writes: "sync", Squash: "root_squash"}}},
		"option in the host": {Path: share, Clients: []Client{{Host: "x(rw,no_root_squash)", Access: "ro", Writes: "sync", Squash: "root_squash"}}},
		"bad access":         {Path: share, Clients: []Client{{Host: "*", Access: "rwx", Writes: "sync", Squash: "root_squash"}}},
		"unknown option":     {Path: share, Clients: []Client{{Host: "*", Access: "ro", Writes: "sync", Squash: "root_squash", Other: []string{"insecure_locks"}}}},
		"twice":              {Path: share, Clients: []Client{ok, ok}},
	} {
		if err := call(t, m.HandleSet, args); err == nil {
			t.Errorf("%s: not refused", name)
		}
	}
	b, _ := os.ReadFile(m.File)
	if string(b) != exports {
		t.Errorf("file changed:\n%s", b)
	}
	// Lines byonas cannot write back, and other files, are left alone.
	for _, p := range []string{"/srv/weird", "/srv/long", "/tank/zfsshared"} {
		if err := m.change(context.Background(), p, ""); err == nil {
			t.Errorf("%s: removed", p)
		}
	}
}

func TestList(t *testing.T) {
	m, _, _, _ := manager(t)
	st, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Installed || !st.Running || len(st.Exports) != 6 {
		t.Fatalf("%+v", st)
	}
	if e := st.Exports[0]; e.Path != "/srv/media" || !e.Active || !e.Editable || e.Line != 4 {
		t.Errorf("media: %+v", e)
	}
	if e := st.Exports[5]; e.Path != "/tank/zfsshared" || e.Editable || e.Active || !e.Missing {
		t.Errorf("zfs: %+v", e)
	}
}

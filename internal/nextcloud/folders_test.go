package nextcloud

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestSlug(t *testing.T) {
	vols := []string{"/a:/nas/media", "/b:/nas/media-2"}
	for name, want := range map[string]string{"Media": "media-3", "Foto's 2024": "foto-s-2024", "...": "folder"} {
		if got := slug(name, vols); got != want {
			t.Errorf("%q: %q, want %q", name, got, want)
		}
	}
}

func TestAccess(t *testing.T) {
	dir := t.TempDir()
	gid := os.Getgid()
	mk := func(name string, mode os.FileMode) string {
		p := filepath.Join(dir, name)
		os.Mkdir(p, 0o700)
		os.Chmod(p, mode)
		return p
	}
	me := []string{}
	if gid != 0 {
		me = append(me, strconv.Itoa(gid))
	}
	for _, tc := range []struct {
		path string
		gids []string
		want string
	}{
		{mk("open", 0o777), nil, "write"},
		{mk("readable", 0o755), nil, "read"},
		{mk("private", 0o700), nil, "none"},
		{mk("group", 0o770), me, "write"},
		{mk("groupread", 0o750), me, "read"},
		{filepath.Join(dir, "gone"), nil, "none"},
	} {
		if gid == 0 && len(tc.gids) == 0 && strings.HasPrefix(filepath.Base(tc.path), "group") {
			continue // root's group never counts
		}
		if _, got := access(tc.path, tc.gids); got != tc.want {
			t.Errorf("%s: %s, want %s", filepath.Base(tc.path), got, tc.want)
		}
	}
}

// withNextcloud is a Manager with Nextcloud installed, and a fake occ that
// keeps a list of mounts.
func withNextcloud(t *testing.T) (*Manager, *fakeStacks, *[]string, string) {
	t.Helper()
	m, st, _, _ := setup(t)
	if err := m.Install(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	html := ""
	for _, v := range volumes(mustDoc(t, m), "nextcloud") {
		if src, dst, _ := strings.Cut(v, ":"); dst == "/var/www/html" {
			html = src
		}
	}
	os.MkdirAll(filepath.Join(html, "config"), 0o755)
	os.WriteFile(filepath.Join(html, "config", "config.php"), []byte("'installed' => true,"), 0o644)
	var calls []string
	mounts := `[]`
	st.exec = func(args []string) (string, error) {
		calls = append(calls, strings.Join(args[2:], " "))
		switch args[2] {
		case "files_external:list":
			return mounts, nil
		case "files_external:create":
			mounts = `[{"mount_id":7,"mount_point":"\/Media","configuration":{"datadir":"\/nas\/media"},"applicable_users":[],"applicable_groups":["admin"]}]`
			return "7\n", nil
		case "files_external:delete":
			mounts = `[]`
		}
		return "", nil
	}
	nas := filepath.Join(t.TempDir(), "media")
	os.Mkdir(nas, 0o775)
	return m, st, &calls, nas
}

func mustDoc(t *testing.T, m *Manager) *yaml.Node {
	t.Helper()
	d, err := m.composeDoc()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestFolders(t *testing.T) {
	m, st, calls, nas := withNextcloud(t)
	ctx := context.Background()
	if err := m.AddFolder(ctx, FolderArgs{Path: nas + "/", Name: "Media"}); err != nil {
		t.Fatal(err)
	}
	want := []string{"files_external:list --output=json", "files_external:create --output=json --config=datadir=/nas/media Media local null::null",
		"files_external:applicable --add-group=admin 7"}
	if !slices.Equal(*calls, want) {
		t.Errorf("occ:\n%s", strings.Join(*calls, "\n"))
	}
	doc := mustDoc(t, m)
	for _, svc := range []string{"nextcloud", "cron"} {
		if !slices.Contains(volumes(doc, svc), nas+":/nas/media") {
			t.Errorf("%s volumes %v", svc, volumes(doc, svc))
		}
	}
	if gid := os.Getgid(); gid != 0 && !slices.Contains(groupAdds(doc), strconv.Itoa(gid)) {
		t.Errorf("group_add %v", groupAdds(doc))
	}
	if !strings.Contains(st.saved, "# Nextcloud, set up by byonas") {
		t.Error("the compose file lost its comments")
	}
	if st.started[len(st.started)-1] != "nextcloud up" {
		t.Errorf("not restarted: %v", st.started)
	}

	list, err := m.Folders(ctx)
	if err != nil || len(list) != 1 || list[0].ID != 7 || list[0].Name != "Media" || list[0].Everyone || list[0].Access == "" {
		t.Errorf("folders %+v %v", list, err)
	}

	for _, bad := range []FolderArgs{
		{Path: nas, Name: "Again"},
		{Path: "/etc/ssh", Name: "Etc"},
		{Path: "relative", Name: "Rel"},
		{Path: filepath.Dir(m.dir()), Name: "Bad name!"},
	} {
		if err := m.AddFolder(ctx, bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	// The folder that holds Nextcloud's own files.
	html := filepath.Dir(strings.SplitN(volumes(doc, "nextcloud")[0], ":", 2)[0])
	if err := m.AddFolder(ctx, FolderArgs{Path: html, Name: "Own"}); err == nil || !strings.Contains(err.Error(), "own files") {
		t.Errorf("own files: %v", err)
	}

	*calls = nil
	if err := m.RemoveFolder(ctx, FolderArgs{Path: nas}); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(*calls, "files_external:delete --yes 7") {
		t.Errorf("occ %v", *calls)
	}
	doc = mustDoc(t, m)
	if slices.Contains(volumes(doc, "cron"), nas+":/nas/media") || len(groupAdds(doc)) != 0 || strings.Contains(st.saved, "group_add:") {
		t.Errorf("left behind: %v %v", volumes(doc, "cron"), groupAdds(doc))
	}
}

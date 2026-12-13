package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestListFolder(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"photos", ".config", "Music", "code"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, "notes.txt"), nil, 0o644)
	os.Symlink(filepath.Join(dir, "photos"), filepath.Join(dir, "pics"))

	f := listFolder(dir)
	var names []string
	for _, d := range f.Dirs {
		names = append(names, d.Name)
		if d.Path != filepath.Join(dir, d.Name) {
			t.Errorf("path of %s = %s", d.Name, d.Path)
		}
	}
	if f.Error != "" || !slices.Equal(names, []string{"code", "Music", "photos", ".config"}) {
		t.Errorf("listFolder = %v, %q", names, f.Error)
	}
	if f := listFolder("relative/path"); f.Error == "" {
		t.Error("a relative path was listed")
	}
	if f := listFolder(dir + "/../" + filepath.Base(dir)); f.Error == "" {
		t.Error("an unclean path was listed")
	}
	if f := listFolder(filepath.Join(dir, "missing")); f.Error == "" {
		t.Error("a missing folder gave no error")
	}
	if runtime.GOOS == "linux" {
		if f := listFolder(""); len(f.Dirs) != 1 || f.Dirs[0].Path != "/" {
			t.Errorf("top = %+v", f.Dirs)
		}
		for _, d := range listFolder("/").Dirs {
			if slices.Contains(pseudo, d.Name) {
				t.Errorf("/%s listed", d.Name)
			}
		}
	}
	if got := listFolders(make([]string, 30)); len(got) != maxList {
		t.Errorf("listed %d folders in one go", len(got))
	}
}

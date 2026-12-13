package agent

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/gsid-nl/byonas/internal/agentproto"
)

// maxList caps how many folders one check-in lists.
const maxList = 20

// pseudo are folders at / of Linux that hold no files: the kernel's views
// and the runtime state.
var pseudo = []string{"proc", "sys", "dev", "run"}

// listFolders lists the subfolders byonas asked for, so the Backups page
// can show a tree to pick from. Only names: never what is in a file.
func listFolders(paths []string) []agentproto.Folder {
	if len(paths) > maxList {
		paths = paths[:maxList]
	}
	out := make([]agentproto.Folder, 0, len(paths))
	for _, p := range paths {
		out = append(out, listFolder(p))
	}
	return out
}

func listFolder(path string) agentproto.Folder {
	f := agentproto.Folder{Path: path, Dirs: []agentproto.Dir{}}
	if path == "" {
		f.Dirs = roots()
		return f
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		f.Error = "not a full path"
		return f
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		f.Error = err.Error()
		return f
	}
	top := runtime.GOOS == "linux" && path == "/"
	for _, e := range entries {
		// Not links: restic keeps a link as a link, it does not follow it.
		if !e.IsDir() || (top && slices.Contains(pseudo, e.Name())) {
			continue
		}
		if len(f.Dirs) == agentproto.MaxDirs {
			f.More = true
			break
		}
		f.Dirs = append(f.Dirs, agentproto.Dir{Name: e.Name(), Path: filepath.Join(path, e.Name())})
	}
	sortDirs(f.Dirs)
	return f
}

// sortDirs: by name, case ignored, hidden folders after the others.
func sortDirs(dirs []agentproto.Dir) {
	slices.SortFunc(dirs, func(a, b agentproto.Dir) int {
		ha, hb := strings.HasPrefix(a.Name, "."), strings.HasPrefix(b.Name, ".")
		if ha != hb {
			if ha {
				return 1
			}
			return -1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
}

// roots is the top of the tree: / on Linux and macOS, the drives on
// Windows.
func roots() []agentproto.Dir {
	if runtime.GOOS != "windows" {
		return []agentproto.Dir{{Name: "/", Path: "/"}}
	}
	var dirs []agentproto.Dir
	for c := 'A'; c <= 'Z'; c++ {
		root := string(c) + `:\`
		if _, err := os.Stat(root); err == nil {
			dirs = append(dirs, agentproto.Dir{Name: string(c) + ":", Path: root})
		}
	}
	return dirs
}

package spotlight

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// inside: path is the folder top or somewhere in it.
func inside(path, top string) bool { return path == top || strings.HasPrefix(path, top+"/") }

func insideAny(path string, tops []string) bool {
	return slices.ContainsFunc(tops, func(t string) bool { return inside(path, t) })
}

// hidden names are not in the index: a Mac does not show them either, and
// .zfs, .Trash or .git hold a lot of them. A name that is not UTF-8 cannot be
// sent as a search result.
func hidden(name string) bool { return strings.HasPrefix(name, ".") || !utf8.ValidString(name) }

// info is what the index keeps of a file or folder, and what tells that a
// folder did not change.
type info struct {
	entry
	ino, changed int64
}

// stat reads name in the folder open as dir, not through a link.
func stat(dir int, name string) (info, error) {
	var st unix.Statx_t
	if err := unix.Statx(dir, name, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st); err != nil {
		return info{}, err
	}
	i := info{ino: int64(st.Ino), changed: st.Ctime.Sec*1e9 + int64(st.Ctime.Nsec)}
	i.folder = st.Mode&unix.S_IFMT == unix.S_IFDIR
	if !i.folder {
		i.size.Int64, i.size.Valid = int64(st.Size), true
	}
	i.modified, i.created = st.Mtime.Sec, st.Mtime.Sec
	if st.Mask&unix.STATX_BTIME != 0 {
		i.created = st.Btime.Sec
	}
	return i, nil
}

func gone(err error) bool { return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) }

// walker brings the index in line with folders on disk.
type walker struct {
	*writer
	log *slog.Logger
	// skip are mount points the walk stays out of.
	skip map[string]bool
	// seen is called after every folder.
	seen func()
}

// walk brings top and every folder in it up to date. A folder in which no
// name came or went since the last time is not read again: its time of change
// says so, which makes a second walk much faster than the first.
func (w *walker) walk(top string) error {
	todo := []string{top}
	for len(todo) > 0 {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		dir := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		more, err := w.read(dir)
		if err != nil {
			return err
		}
		for _, name := range more {
			if path := dir + "/" + name; !isPackage(name) && !w.skip[path] {
				todo = append(todo, path)
			}
		}
		if err := w.save(false); err != nil {
			return err
		}
		if w.seen != nil {
			w.seen()
		}
	}
	return nil
}

// read brings one folder up to date and returns the names of the folders in
// it. What cannot be read keeps what the index has: a disk with errors is no
// reason to forget files.
func (w *walker) read(dir string) ([]string, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if gone(err) {
		return nil, w.removeTree(dir)
	}
	if err != nil {
		w.log.Warn("search index: folder not read", "err", err)
		return nil, nil
	}
	defer f.Close()
	fd := int(f.Fd())
	now, err := stat(fd, ".")
	if err != nil {
		w.log.Warn("search index: folder not read", "folder", dir, "err", err)
		return nil, nil
	}
	known, err := w.folder(dir)
	if err != nil {
		return nil, err
	}
	old := map[string]entry{}
	if known.id != 0 {
		if old, err = w.entries(known.id); err != nil {
			return nil, err
		}
		if known.ino == now.ino && known.changed == now.changed {
			return folders(old), nil
		}
	}
	names, err := f.Readdirnames(-1)
	if err != nil {
		w.log.Warn("search index: folder not read", "err", err)
		return folders(old), nil
	}
	if known.id == 0 {
		// Not finished yet: no time of change fits 0.
		if err := w.setFolder(dir, now.ino, 0); err != nil {
			return nil, err
		}
		if known, err = w.folder(dir); err != nil {
			return nil, err
		}
	}
	found := map[string]entry{}
	for _, name := range names {
		if hidden(name) {
			continue
		}
		i, err := stat(fd, name)
		if err != nil {
			if !gone(err) {
				w.log.Warn("search index: file not read", "file", filepath.Join(dir, name), "err", err)
			}
			continue
		}
		found[name] = i.entry
		if was, ok := old[name]; !ok || was != i.entry {
			if err := w.setEntry(known.id, name, i.entry); err != nil {
				return nil, err
			}
		}
	}
	for name, was := range old {
		if e, ok := found[name]; !ok || was.folder && !e.folder {
			if was.folder {
				if err := w.removeTree(dir + "/" + name); err != nil {
					return nil, err
				}
			}
			if !ok {
				if err := w.removeEntry(known.id, name); err != nil {
					return nil, err
				}
			}
		}
	}
	// The time from before the names were read: a file that came in between
	// makes the next walk read the folder again.
	return folders(found), w.setFolder(dir, now.ino, now.changed)
}

func folders(list map[string]entry) []string {
	var names []string
	for name, e := range list {
		if e.folder {
			names = append(names, name)
		}
	}
	return names
}

// apply brings one name in a folder up to date, after the kernel told about a
// change. The time of change of the folder itself stays as it was in the
// index: should other news get lost, the next walk reads the folder.
func (w *walker) apply(dir, name string) error {
	if hidden(name) {
		return nil
	}
	parent, err := w.folder(dir)
	if err != nil || parent.id == 0 {
		// The folder is new as well, or one the index stays out of. A new
		// one is walked when its own news is read.
		return err
	}
	path := dir + "/" + name
	i, err := stat(unix.AT_FDCWD, path)
	if err != nil && !gone(err) {
		w.log.Warn("search index: file not read", "file", path, "err", err)
		return nil
	}
	if !i.folder { // also when it is gone
		was, ferr := w.folder(path)
		if ferr == nil && was.id != 0 {
			ferr = w.removeTree(path)
		}
		if ferr != nil {
			return ferr
		}
	}
	if err != nil {
		return w.removeEntry(parent.id, name)
	}
	if err := w.setEntry(parent.id, name, i.entry); err != nil {
		return err
	}
	if !i.folder || isPackage(name) || w.skip[path] {
		return w.save(false)
	}
	return w.walk(path)
}

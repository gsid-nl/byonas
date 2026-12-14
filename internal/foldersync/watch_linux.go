package foldersync

import (
	"context"
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const watchMask = syscall.IN_CLOSE_WRITE | syscall.IN_CREATE | syscall.IN_DELETE | syscall.IN_MOVED_FROM |
	syscall.IN_MOVED_TO | syscall.IN_ATTRIB | syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF |
	syscall.IN_ONLYDIR | syscall.IN_DONT_FOLLOW | syscall.IN_EXCL_UNLINK

type watcher struct {
	root  string
	fd    int
	f     *os.File
	paths map[int32]string
}

// Watch watches dir and every folder in it with inotify and calls changed
// for each change, until ctx ends or dir goes; then done gets the reason
// (nil when ctx ended). An error means it could not start.
func Watch(ctx context.Context, dir string, changed func()) (done <-chan error, err error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	w := &watcher{root: dir, fd: fd, f: os.NewFile(uintptr(fd), "inotify"), paths: map[int32]string{}}
	if err := w.add(dir); err != nil {
		w.f.Close()
		return nil, err
	}
	out := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { w.f.Close() })
	go func() {
		defer stop()
		defer w.f.Close()
		err := w.read(changed)
		if ctx.Err() != nil {
			err = nil
		}
		out <- err
	}()
	return out, nil
}

// add watches p and the folders in it; only p itself must work.
func (w *watcher) add(p string) error {
	return filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			if q == p {
				return err
			}
			return nil // gone meanwhile
		}
		if !d.IsDir() {
			return nil
		}
		if d.Name() == TrashDir && filepath.Dir(q) == w.root {
			return filepath.SkipDir
		}
		wd, err := syscall.InotifyAddWatch(w.fd, q, watchMask)
		switch {
		case errors.Is(err, syscall.ENOSPC):
			return ErrTooManyFolders
		case err != nil && q == p:
			return err
		case err == nil:
			w.paths[int32(wd)] = q
		}
		return nil
	})
}

var errGone = errors.New("the folder went away")

func (w *watcher) read(changed func()) error {
	buf := make([]byte, 64<<10)
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			return err
		}
		for off := 0; off+syscall.SizeofInotifyEvent <= n; {
			wd := int32(binary.NativeEndian.Uint32(buf[off:]))
			mask := binary.NativeEndian.Uint32(buf[off+4:])
			size := int(binary.NativeEndian.Uint32(buf[off+12:]))
			off += syscall.SizeofInotifyEvent
			name := strings.TrimRight(string(buf[off:min(off+size, n)]), "\x00")
			off += size
			if err := w.event(wd, mask, name, changed); err != nil {
				return err
			}
		}
	}
}

func (w *watcher) event(wd int32, mask uint32, name string, changed func()) error {
	switch {
	case mask&syscall.IN_Q_OVERFLOW != 0:
		changed()
		return nil
	case mask&syscall.IN_IGNORED != 0:
		delete(w.paths, wd)
		if len(w.paths) == 0 {
			changed()
			return errGone
		}
		return nil
	}
	dir, ok := w.paths[wd]
	if !ok {
		return nil
	}
	if dir == w.root && (name == TrashDir || mask&(syscall.IN_DELETE_SELF|syscall.IN_MOVE_SELF) != 0) {
		if name == TrashDir {
			return nil
		}
		changed()
		return errGone
	}
	if strings.HasPrefix(name, tmpPrefix) {
		return nil
	}
	if mask&syscall.IN_ISDIR != 0 && mask&(syscall.IN_CREATE|syscall.IN_MOVED_TO) != 0 {
		if err := w.add(filepath.Join(dir, name)); errors.Is(err, ErrTooManyFolders) {
			changed()
			return err
		}
	}
	changed()
	return nil
}

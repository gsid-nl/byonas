package spotlight

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"
)

// watcher hears from the kernel which names change on the file systems of the
// shares, whoever changes them: Samba, NFS, an app or someone on the NAS
// itself. One mark covers a whole file system, so it costs no memory per
// folder, as inotify does.
type watcher struct {
	log *slog.Logger
	f   *os.File
	fd  int // of f, whose Fd would make it blocking
	// ready gets a value when there is news.
	ready chan struct{}

	mu   sync.Mutex
	news map[change]bool
	lost bool // more news than was kept: walk everything
	// points are the mount points of a file system, by its id.
	points map[[8]byte][]string
}

// change is a name in a folder; the folder is a file handle, which a path has
// to be found for.
type change struct {
	fs     [8]byte
	kind   int32
	handle string
	name   string
}

// manyNews is how much news is kept: more than that, such as when a million
// files are unpacked, and a walk is faster.
const manyNews = 50_000

func newWatcher(log *slog.Logger) (*watcher, error) {
	fd, err := unix.FanotifyInit(unix.FAN_CLASS_NOTIF|unix.FAN_CLOEXEC|unix.FAN_NONBLOCK|unix.FAN_REPORT_DFID_NAME, unix.O_RDONLY)
	if err != nil {
		return nil, fmt.Errorf("fanotify: %w", err)
	}
	w := &watcher{log: log, f: os.NewFile(uintptr(fd), "fanotify"), fd: fd, ready: make(chan struct{}, 1), news: map[change]bool{}, points: map[[8]byte][]string{}}
	go w.listen()
	return w, nil
}

func (w *watcher) close() { w.f.Close() }

const wanted = unix.FAN_CREATE | unix.FAN_DELETE | unix.FAN_MOVED_FROM | unix.FAN_MOVED_TO | unix.FAN_CLOSE_WRITE | unix.FAN_ONDIR

// watch asks for news of these mounts and no others, and returns the mount
// points of which the kernel sends none: not every file system can.
func (w *watcher) watch(mounts []mount) []string {
	points := map[[8]byte][]string{}
	var deaf []string
	unix.FanotifyMark(w.fd, unix.FAN_MARK_FLUSH|unix.FAN_MARK_FILESYSTEM, 0, unix.AT_FDCWD, "/")
	for _, m := range mounts {
		if m.elsewhere() {
			// Only what this machine changes would be news.
			deaf = append(deaf, m.point)
			continue
		}
		var st unix.Statfs_t
		err := unix.Statfs(m.point, &st)
		if err == nil {
			err = unix.FanotifyMark(w.fd, unix.FAN_MARK_ADD|unix.FAN_MARK_FILESYSTEM, wanted, unix.AT_FDCWD, m.point)
		}
		if err != nil {
			w.log.Info("search index: no news of changes here", "mount", m.point, "type", m.kind, "err", err)
			deaf = append(deaf, m.point)
			continue
		}
		id := *(*[8]byte)(unsafe.Pointer(&st.Fsid))
		points[id] = append(points[id], m.point)
	}
	w.mu.Lock()
	w.points = points
	w.mu.Unlock()
	return deaf
}

func (w *watcher) listen() {
	buf := make([]byte, 256<<10)
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			return // closed
		}
		list, lost := parseNews(buf[:n])
		w.mu.Lock()
		for _, c := range list {
			w.news[c] = true
		}
		if lost || len(w.news) > manyNews {
			w.lost = true
			clear(w.news)
		}
		w.mu.Unlock()
		select {
		case w.ready <- struct{}{}:
		default:
		}
	}
}

// parseNews reads what fanotify(7) sends: events, each with a record that
// holds the handle of a folder and a name in it. lost: the kernel's own queue
// was full.
func parseNews(b []byte) (list []change, lost bool) {
	const meta = int(unsafe.Sizeof(unix.FanotifyEventMetadata{}))
	for len(b) >= meta {
		size := int(binary.NativeEndian.Uint32(b))
		head := int(binary.NativeEndian.Uint16(b[6:]))
		if size < head || size > len(b) || head < meta {
			return list, true
		}
		if binary.NativeEndian.Uint64(b[8:])&unix.FAN_Q_OVERFLOW != 0 {
			lost = true
		}
		// type, padding, length (2 bytes), file system (8), handle length (4),
		// handle type (4), handle, name.
		for r := b[head:size]; len(r) >= 20; {
			l, h := int(binary.NativeEndian.Uint16(r[2:])), int(binary.NativeEndian.Uint32(r[12:]))
			if l < 20+h || l > len(r) || h < 0 {
				return list, true
			}
			if r[0] == unix.FAN_EVENT_INFO_TYPE_DFID_NAME {
				name, _, _ := bytes.Cut(r[20+h:l], []byte{0})
				// "." is the folder itself, of which only the names in it count.
				if n := string(name); n != "" && n != "." {
					list = append(list, change{fs: [8]byte(r[4:12]), kind: int32(binary.NativeEndian.Uint32(r[16:])), handle: string(r[20 : 20+h]), name: n})
				}
			}
			r = r[l:]
		}
		b = b[size:]
	}
	return list, lost
}

// named is a change with the path of its folder.
type named struct{ dir, name string }

// take returns the news so far, as far as it is about the folders in tops.
func (w *watcher) take(tops []string) (list []named, lost bool) {
	w.mu.Lock()
	news, points := w.news, w.points
	lost = w.lost
	w.news, w.lost = map[change]bool{}, false
	w.mu.Unlock()

	type folder struct {
		fs     [8]byte
		kind   int32
		handle string
	}
	paths := map[folder][]string{}
	// The mounts are open only now: one that stays open cannot be unmounted,
	// nor its dataset destroyed.
	open := map[string]int{}
	defer func() {
		for _, fd := range open {
			unix.Close(fd)
		}
	}()
	for c := range news {
		f := folder{c.fs, c.kind, c.handle}
		dirs, known := paths[f]
		if !known {
			for _, point := range points[c.fs] {
				fd, ok := open[point]
				if !ok {
					var err error
					if fd, err = unix.Open(point, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0); err != nil {
						continue
					}
					open[point] = fd
				}
				if dir := pathOf(fd, c.kind, c.handle); insideAny(dir, tops) {
					dirs = append(dirs, dir)
				}
			}
			paths[f] = dirs
		}
		for _, dir := range dirs {
			list = append(list, named{dir, c.name})
		}
	}
	return list, lost
}

// pathOf is the path of the folder with this handle on the mount open as fd;
// empty when it is gone.
func pathOf(fd int, kind int32, handle string) string {
	d, err := unix.OpenByHandleAt(fd, unix.NewFileHandle(kind, []byte(handle)), unix.O_PATH|unix.O_CLOEXEC)
	if err != nil {
		return ""
	}
	defer unix.Close(d)
	path, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", d))
	if err != nil || !filepath.IsAbs(path) || strings.HasSuffix(path, " (deleted)") {
		return ""
	}
	return path
}

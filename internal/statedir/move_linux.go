package statedir

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// webDir is byonas-web's.
const webDir = "/var/lib/byonas"

// Up to 0.3.3 byonasd kept its files in webDir. files move over; dirs held
// the old version of a file while a change waited to be confirmed, for two
// minutes at most, and are only cleaned up: the timer that takes back a
// change made just before the update still reads them.
var (
	files = []string{"alerts.json", "offsite.json", "foldersync.json", "apt.log"}
	dirs  = []string{"network", "wireguard"}
)

// Move makes Dir and brings over what an older byonasd left in webDir.
// byonasd runs it first thing at every start; after the first there is
// nothing left to do.
func Move(log *slog.Logger) { move(log, webDir, Dir, 0) }

func move(log *slog.Logger, from, to string, owner uint32) {
	if err := os.MkdirAll(to, 0o700); err != nil {
		log.Error("the state folder", "err", err)
		return
	}
	for _, name := range files {
		src, dst := filepath.Join(from, name), filepath.Join(to, name)
		if _, err := os.Lstat(dst); err == nil {
			os.RemoveAll(src)
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				log.Warn("moving to the state folder", "err", err)
			}
			continue
		}
		// Looked at here, where nobody else can swap it any more.
		if !own(dst, owner) {
			log.Warn("not byonasd's own file, dropped", "file", src)
			os.RemoveAll(dst)
		}
	}
	for _, name := range dirs {
		dir := filepath.Join(from, name)
		if fi, err := os.Lstat(dir); err == nil && time.Since(fi.ModTime()) > 10*time.Minute {
			os.RemoveAll(dir)
		}
	}
}

// own says whether file is a plain file of owner, under this name only.
func own(file string, owner uint32) bool {
	fi, err := os.Lstat(file)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Uid == owner && st.Nlink == 1
}

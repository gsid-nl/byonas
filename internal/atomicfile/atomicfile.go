// Package atomicfile replaces a file in one step: whoever reads it, gets the
// old file or the whole new one. That also holds when the disk is full, when
// byonas is killed half way, and when the power goes out: the new data is on
// the disk before it takes the old file's place.
package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
)

// Write makes file hold data, with mode, also when it had another one.
func Write(file string, data []byte, mode os.FileMode) error {
	return write(file, data, mode, -1)
}

// WriteKeep is Write that leaves the mode of a file that is there alone;
// mode is for a new one.
func WriteKeep(file string, data []byte, mode os.FileMode) error {
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode().Perm()
	}
	return write(file, data, mode, -1)
}

// WriteGroup is Write that gives the file to root and group gid; -1 leaves
// the group as it comes.
func WriteGroup(file string, data []byte, mode os.FileMode, gid int) error {
	return write(file, data, mode, gid)
}

func write(file string, data []byte, mode os.FileMode, gid int) error {
	// Hidden, and no known suffix: nothing that reads the folder takes it.
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil && gid >= 0 {
		err = tmp.Chown(0, gid)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), file); err != nil {
		return err
	}
	SyncDir(filepath.Dir(file))
	return nil
}

// SyncDir has the disk remember which files dir holds. Not every file
// system can; there is nothing to do about that.
func SyncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
}

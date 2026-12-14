//go:build !windows

package agent

import (
	"os"
	"path/filepath"
	"syscall"
)

// ownLikeParent gives the folder a restore made the owner and permissions
// of the folder it is in. restic runs as root and makes it root's with
// mode 0700, so a restore into a home folder would be one its owner cannot
// open; the files inside keep what they had in the backup.
func ownLikeParent(target string) error {
	fi, err := os.Stat(filepath.Dir(target))
	if err != nil {
		return err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return nil
	}
	if err := os.Chown(target, int(st.Uid), int(st.Gid)); err != nil {
		return err
	}
	return os.Chmod(target, fi.Mode().Perm())
}

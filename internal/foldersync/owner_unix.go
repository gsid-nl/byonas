//go:build !windows

package foldersync

import (
	"os"
	"syscall"
)

// owner gives a new file or folder the owner of the synced folder.
func owner(r *os.Root, p string) {
	if fi, err := r.Stat("."); err == nil {
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			r.Lchown(p, int(st.Uid), int(st.Gid))
		}
	}
}

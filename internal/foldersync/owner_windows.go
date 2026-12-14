package foldersync

import "os"

// owner: a new file on Windows takes the rights of its folder by itself.
func owner(r *os.Root, p string) {}

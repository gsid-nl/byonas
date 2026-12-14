//go:build !linux

package foldersync

import "context"

// Watch is not supported on this system: rounds run on a timer.
func Watch(ctx context.Context, dir string, changed func()) (done <-chan error, err error) {
	return nil, ErrNoWatch
}

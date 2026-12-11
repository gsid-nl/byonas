//go:build !linux || !cgo

package pam

import "errors"

// Check always fails in a build without cgo: PAM is a C library.
func Check(service, user, password, rhost string) error {
	return errors.New("pam: byonasd was built without cgo, so without PAM")
}

// Account always fails in a build without cgo.
func Account(service, user, rhost string) error {
	return errors.New("pam: byonasd was built without cgo, so without PAM")
}

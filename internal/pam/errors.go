package pam

import "errors"

// Errors Check returns for a refused login. Anything else is a fault in PAM
// or its configuration.
var (
	ErrDenied          = errors.New("wrong user name or password")
	ErrPasswordExpired = errors.New("the password has expired")
	ErrAccountExpired  = errors.New("the account has expired")
)

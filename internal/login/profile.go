package login

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"

	"github.com/gsid-nl/byonas/internal/pam"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// The account that is logged in may change its own full name and login
// password. byonas-web takes User from the session, never from the page.

// NameArgs are the arguments of auth.name.
type NameArgs struct {
	User     string `json:"user"`
	FullName string `json:"full_name"`
}

// PasswordArgs are the arguments of auth.password: the current password
// is checked first, as passwd does.
type PasswordArgs struct {
	User     string `json:"user"`
	Current  string `json:"current"`
	Password string `json:"password"`
	Remote   string `json:"remote"`
}

// ErrWrongPassword is the answer to a current password that is not right.
var ErrWrongPassword = rpc.BadRequest("the current password is not right")

func run(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

func failed(what string, out []byte, err error) error {
	msg := strings.TrimSpace(string(out))
	if msg == "" {
		msg = err.Error()
	}
	return &rpc.Error{Code: rpc.CodeFailed, Message: what + ": " + msg}
}

// SetName changes the full name of an account that may manage the NAS
// (chfn, which keeps the other fields of the comment).
func (c *Checker) SetName(ctx context.Context, a NameArgs) error {
	switch {
	case !userName.MatchString(a.User):
		return rpc.BadRequest("invalid user name")
	case strings.ContainsAny(a.FullName, ":,=\n\r\x00"):
		return rpc.BadRequest("a name cannot hold : , = or a line break")
	case len(a.FullName) > 100:
		return rpc.BadRequest("a name is at most 100 characters")
	}
	if res, err := c.admin(a.User); err != nil || !res.OK {
		return rpc.BadRequest("%s may not manage the NAS", a.User)
	}
	if out, err := c.Run(ctx, nil, "chfn", "-f", strings.TrimSpace(a.FullName), a.User); err != nil {
		return failed("chfn", out, err)
	}
	c.Log.Info("full name changed", "user", a.User)
	return nil
}

// SetPassword changes the login password, after PAM accepted the current
// one. The system's password rules (chpasswd goes through PAM) still apply.
func (c *Checker) SetPassword(ctx context.Context, a PasswordArgs) error {
	switch {
	case !userName.MatchString(a.User):
		return rpc.BadRequest("invalid user name")
	case len(a.Password) < 8:
		return rpc.BadRequest("a password has at least 8 characters")
	case len(a.Password) > 128:
		return rpc.BadRequest("a password has at most 128 characters")
	case strings.ContainsAny(a.Password, "\n\r\x00"):
		return rpc.BadRequest("a password cannot hold a line break")
	case a.Password == a.Current:
		return rpc.BadRequest("the new password is the current one")
	}
	if res, err := c.admin(a.User); err != nil || !res.OK {
		return rpc.BadRequest("%s may not manage the NAS", a.User)
	}
	switch err := c.PAM(c.Service, a.User, a.Current, a.Remote); {
	case errors.Is(err, pam.ErrDenied):
		c.Log.Info("password change refused", "user", a.User, "remote", a.Remote)
		return ErrWrongPassword
	case errors.Is(err, pam.ErrPasswordExpired):
		// The reason to change it: go on.
	case err != nil:
		return err
	}
	if out, err := c.Run(ctx, []byte(a.User+":"+a.Password+"\n"), "chpasswd"); err != nil {
		return failed("chpasswd", out, err)
	}
	c.Log.Info("login password changed", "user", a.User, "remote", a.Remote)
	return nil
}

func handle[T any](fn func(context.Context, T) error) rpc.Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var a T
		if err := rpc.DecodeArgs(raw, &a); err != nil {
			return nil, err
		}
		if err := fn(ctx, a); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
}

// HandleName is auth.name.
func (c *Checker) HandleName() rpc.Handler { return handle(c.SetName) }

// HandlePassword is auth.password.
func (c *Checker) HandlePassword() rpc.Handler { return handle(c.SetPassword) }

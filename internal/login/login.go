// Package login is byonasd's side of a password login: it checks the
// password through PAM and whether the account may manage the NAS. byonas-web
// keeps the sessions; it never sees /etc/shadow.
package login

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os/user"
	"regexp"
	"slices"
	"strings"

	"github.com/gsid-nl/byonas/internal/pam"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// Args are the arguments of auth.login.
type Args struct {
	User     string `json:"user"`
	Password string `json:"password"`
	// Remote is the client address byonas-web saw, for PAM and the log.
	Remote string `json:"remote"`
}

// Result is what auth.login returns. A refused login is a normal result,
// not an error: Reason says why, in a word byonas-web turns into text.
type Result struct {
	OK     bool   `json:"ok"`
	User   string `json:"user,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Reasons for a refused login.
const (
	ReasonDenied   = "denied"    // wrong user name or password, or a locked account
	ReasonExpired  = "expired"   // password or account expired
	ReasonNotAdmin = "not_admin" // right password, but not in the admin group
)

// userName is what Debian's adduser accepts, plus upper case.
var userName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)

// Checker runs logins. PAM and InGroup are replaceable for tests.
type Checker struct {
	Service    string // PAM service, /etc/pam.d/<Service>
	AdminGroup string // only members may log in
	Log        *slog.Logger
	PAM        func(service, user, password, rhost string) error
	InGroup    func(user, group string) (bool, error)
}

// NewChecker returns a Checker that uses the system's PAM and group database.
func NewChecker(log *slog.Logger, service, adminGroup string) *Checker {
	return &Checker{Service: service, AdminGroup: adminGroup, Log: log, PAM: pam.Check, InGroup: inGroup}
}

// Handle is the rpc handler for auth.login.
func (c *Checker) Handle(ctx context.Context, raw json.RawMessage) (any, error) {
	var a Args
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if !userName.MatchString(a.User) {
		return nil, rpc.BadRequest("invalid user name")
	}
	if a.Password == "" || len(a.Password) > 4096 || strings.ContainsRune(a.Password, 0) {
		return nil, rpc.BadRequest("invalid password")
	}
	if len(a.Remote) > 64 {
		return nil, rpc.BadRequest("invalid remote address")
	}

	res, err := c.login(a)
	if err != nil {
		c.Log.Error("login failed", "user", a.User, "remote", a.Remote, "err", err)
		return nil, err
	}
	c.Log.Info("login", "user", a.User, "remote", a.Remote, "ok", res.OK, "reason", res.Reason)
	return res, nil
}

func (c *Checker) login(a Args) (Result, error) {
	switch err := c.PAM(c.Service, a.User, a.Password, a.Remote); {
	case errors.Is(err, pam.ErrDenied):
		return Result{Reason: ReasonDenied}, nil
	case errors.Is(err, pam.ErrPasswordExpired), errors.Is(err, pam.ErrAccountExpired):
		return Result{Reason: ReasonExpired}, nil
	case err != nil:
		return Result{}, err
	}
	ok, err := c.InGroup(a.User, c.AdminGroup)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{Reason: ReasonNotAdmin}, nil
	}
	return Result{OK: true, User: a.User}, nil
}

func inGroup(name, group string) (bool, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return false, err
	}
	g, err := user.LookupGroup(group)
	if err != nil {
		var unknown user.UnknownGroupError
		if errors.As(err, &unknown) {
			return false, nil
		}
		return false, err
	}
	ids, err := u.GroupIds()
	if err != nil {
		return false, err
	}
	return slices.Contains(ids, g.Gid), nil
}

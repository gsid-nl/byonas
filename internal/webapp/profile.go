package webapp

import (
	"errors"
	"net/http"
	"os/user"
	"sort"
	"strings"

	"github.com/gsid-nl/byonas/internal/login"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// fullName is the account's name from the GECOS field of /etc/passwd, which
// anyone may read; empty when the account has none.
func fullName(name string) string {
	u, err := user.Lookup(name)
	if err != nil {
		return ""
	}
	n, _, _ := strings.Cut(u.Name, ",")
	if n = strings.TrimSpace(n); n == name {
		return ""
	}
	return n
}

func sessionFor(name string) sessionResponse {
	return sessionResponse{User: name, Name: fullName(name)}
}

type profileResponse struct {
	User   string   `json:"user"`
	Name   string   `json:"name,omitempty"`
	Home   string   `json:"home,omitempty"`
	Groups []string `json:"groups"`
}

// profile answers who is logged in: the account as /etc/passwd and
// /etc/group know it.
func (a *app) profile(w http.ResponseWriter, r *http.Request) {
	name, _ := a.currentUser(r)
	res := profileResponse{User: name, Name: fullName(name), Groups: []string{}}
	if u, err := user.Lookup(name); err == nil {
		res.Home = u.HomeDir
		ids, _ := u.GroupIds()
		for _, id := range ids {
			if g, err := user.LookupGroupId(id); err == nil {
				res.Groups = append(res.Groups, g.Name)
			}
		}
		sort.Strings(res.Groups)
	}
	writeJSON(w, http.StatusOK, res)
}

// profileName changes the full name of the account that is logged in.
func (a *app) profileName(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FullName string `json:"full_name"`
	}
	if !readBody(w, r, &req) {
		return
	}
	name, _ := a.currentUser(r)
	if a.call(w, r, "auth.name", login.NameArgs{User: name, FullName: req.FullName}, nil) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// profilePassword changes the login password of the account that is
// logged in. A wrong current password counts as a failed login.
func (a *app) profilePassword(w http.ResponseWriter, r *http.Request) {
	addr := clientAddr(r)
	if a.tooManyFailures(w, addr) {
		return
	}
	var req struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if !readBody(w, r, &req) {
		return
	}
	name, _ := a.currentUser(r)
	err := a.daemon.Call(r.Context(), "auth.password", login.PasswordArgs{User: name, Current: req.Current, Password: req.Password, Remote: addr}, nil)
	var e *rpc.Error
	if errors.As(err, &e) && e.Message == login.ErrWrongPassword.Message {
		a.throttle.fail(addr)
	}
	if a.answer(w, "auth.password", err) {
		w.WriteHeader(http.StatusNoContent)
	}
}

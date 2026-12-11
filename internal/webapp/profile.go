package webapp

import (
	"net/http"
	"os/user"
	"sort"
	"strings"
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

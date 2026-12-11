package smb

import (
	"context"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Accounts for the shares only: byonas makes them for people who open
// the shares and nothing else. They cannot log in (no password, shell
// nologin), have no home folder and are in no admin group. The accounts
// that were there already stay as they are: byonas never deletes those.

// NoLogin is the shell of an account for the shares only.
const NoLogin = "/usr/sbin/nologin"

// accountName is Debian's rule for a new account, kept short.
var accountName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// shareOnly says whether an account's shell keeps it from logging in.
func shareOnly(shell string) bool {
	return strings.HasSuffix(shell, "/nologin") || strings.HasSuffix(shell, "/false")
}

// AccountArgs are the arguments of smb.account.add.
type AccountArgs struct {
	Name     string   `json:"name"`
	FullName string   `json:"full_name"`
	Password string   `json:"password"`
	Groups   []string `json:"groups"`
}

// GroupArgs are the arguments of smb.group.add, smb.group.delete and
// smb.group.members (which sets Members, the accounts in it besides
// those for whom it is the own group).
type GroupArgs struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

func checkPassword(pw string) error {
	switch {
	case len(pw) < 8:
		return rpc.BadRequest("a password has at least 8 characters")
	case len(pw) > 128:
		return rpc.BadRequest("a password has at most 128 characters")
	case strings.ContainsAny(pw, "\n\r\x00"):
		return rpc.BadRequest("a password cannot hold a line break")
	}
	return nil
}

func (m *Manager) group(name string) (Group, error) {
	list, err := m.groups()
	if err != nil {
		return Group{}, err
	}
	i := slices.IndexFunc(list, func(g Group) bool { return g.Name == name })
	if i < 0 {
		return Group{}, rpc.BadRequest("%s is not a group byonas manages: users, or a group made for people (gid 1000 and up)", name)
	}
	return list[i], nil
}

// usedBy names the shares that name who (an account, or @group) in their
// users, or give their files to group.
func (m *Manager) usedBy(who, group string) ([]string, error) {
	_, _, list, err := m.read()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, sh := range list {
		if slices.Contains(sh.Users, who) || group != "" && sh.Group == group {
			out = append(out, sh.Name)
		}
	}
	return out, nil
}

// AddAccount makes an account for the shares only, with its Samba
// password, in the groups given. When a step after adduser fails, the
// account is removed again.
func (m *Manager) AddAccount(ctx context.Context, a AccountArgs) error {
	switch {
	case !accountName.MatchString(a.Name):
		return rpc.BadRequest("an account name has lower-case letters, digits, _ or -, up to 32, and starts with a letter")
	case strings.ContainsAny(a.FullName, ":,\n\r\x00"):
		return rpc.BadRequest("the full name cannot hold : , or a line break")
	case len(a.FullName) > 100:
		return rpc.BadRequest("the full name is at most 100 characters")
	}
	if err := checkPassword(a.Password); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := os.Stat(m.Testparm); err != nil {
		return errNotInstalled
	}
	for _, g := range a.Groups {
		if _, err := m.group(g); err != nil {
			return err
		}
	}
	if exists, err := m.known(a.Name); err != nil {
		return err
	} else if exists {
		return rpc.BadRequest("there is an account or group called %s already", a.Name)
	}
	if out, err := m.run(ctx, nil, "adduser", "--disabled-login", "--no-create-home", "--home", "/nonexistent",
		"--shell", NoLogin, "--comment", a.FullName, a.Name); err != nil {
		return smbErr("adduser", out, err)
	}
	undo := func(e error) error {
		if out, err := m.run(ctx, nil, "deluser", a.Name); err != nil {
			m.Log.Error("removing a half-made account", "user", a.Name, "err", smbErr("deluser", out, err))
		}
		return e
	}
	pw := []byte(a.Password + "\n" + a.Password + "\n")
	if out, err := m.run(ctx, pw, "smbpasswd", "-s", "-a", a.Name); err != nil {
		return undo(smbErr("smbpasswd -a", out, err))
	}
	for _, g := range a.Groups {
		if out, err := m.run(ctx, nil, "adduser", a.Name, g); err != nil {
			m.run(ctx, nil, "smbpasswd", "-x", a.Name)
			return undo(smbErr("adduser "+a.Name+" "+g, out, err))
		}
	}
	m.Log.Info("share account added", "user", a.Name, "groups", a.Groups)
	return nil
}

// known says whether name is an account or a group already.
func (m *Manager) known(name string) (bool, error) {
	for _, file := range []string{m.Passwd, m.GroupFile} {
		lines, err := readLines(file)
		if err != nil {
			return false, err
		}
		for _, l := range lines {
			if n, _, _ := strings.Cut(l, ":"); n == name {
				return true, nil
			}
		}
	}
	return false, nil
}

// DeleteAccount removes an account for the shares only, and its Samba
// password. Accounts that can log in are not byonas's to remove. Files it
// owns keep its number as their owner.
func (m *Manager) DeleteAccount(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.account(ctx, name)
	if err != nil {
		return err
	}
	if !u.ShareOnly {
		return rpc.BadRequest("%s can log in on this machine: byonas only removes the accounts that are for the shares only", name)
	}
	if used, err := m.usedBy(name, ""); err != nil {
		return err
	} else if len(used) > 0 {
		return rpc.BadRequest("share %s names %s: take it out there first", strings.Join(used, ", "), name)
	}
	if u.Samba {
		if out, err := m.run(ctx, nil, "smbpasswd", "-x", name); err != nil {
			return smbErr("smbpasswd -x", out, err)
		}
	}
	if out, err := m.run(ctx, nil, "deluser", name); err != nil {
		return smbErr("deluser", out, err)
	}
	m.Log.Info("share account removed", "user", name)
	return nil
}

// AddGroup makes a group for people, with members.
func (m *Manager) AddGroup(ctx context.Context, a GroupArgs) error {
	if !accountName.MatchString(a.Name) {
		return rpc.BadRequest("a group name has lower-case letters, digits, _ or -, up to 32, and starts with a letter")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if exists, err := m.known(a.Name); err != nil {
		return err
	} else if exists {
		return rpc.BadRequest("there is an account or group called %s already", a.Name)
	}
	if err := m.checkMembers(ctx, a.Members); err != nil {
		return err
	}
	if out, err := m.run(ctx, nil, "addgroup", a.Name); err != nil {
		return smbErr("addgroup", out, err)
	}
	for _, u := range a.Members {
		if out, err := m.run(ctx, nil, "adduser", u, a.Name); err != nil {
			return smbErr("adduser "+u+" "+a.Name, out, err)
		}
	}
	m.Log.Info("group added", "group", a.Name, "members", a.Members)
	return nil
}

func (m *Manager) checkMembers(ctx context.Context, members []string) error {
	users, err := m.users(ctx)
	if err != nil {
		return err
	}
	for i, u := range members {
		if !slices.ContainsFunc(users, func(x User) bool { return x.Name == u }) {
			return rpc.BadRequest("%s is not an account byonas manages", u)
		}
		if slices.Contains(members[:i], u) {
			return rpc.BadRequest("%s is named twice", u)
		}
	}
	return nil
}

// SetMembers makes members the accounts in a group, besides those for
// whom it is the own group, who stay.
func (m *Manager) SetMembers(ctx context.Context, a GroupArgs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, err := m.group(a.Name)
	if err != nil {
		return err
	}
	if err := m.checkMembers(ctx, a.Members); err != nil {
		return err
	}
	for _, u := range a.Members {
		if !slices.Contains(g.Members, u) {
			if out, err := m.run(ctx, nil, "adduser", u, g.Name); err != nil {
				return smbErr("adduser "+u+" "+g.Name, out, err)
			}
		}
	}
	for _, u := range g.Members {
		if !slices.Contains(a.Members, u) && !slices.Contains(g.Primary, u) {
			if out, err := m.run(ctx, nil, "deluser", u, g.Name); err != nil {
				return smbErr("deluser "+u+" "+g.Name, out, err)
			}
		}
	}
	m.Log.Info("group members set", "group", g.Name, "members", a.Members)
	return nil
}

// DeleteGroup removes a group for people that no share uses and that is no
// account's own group.
func (m *Manager) DeleteGroup(ctx context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, err := m.group(name)
	if err != nil {
		return err
	}
	switch {
	case g.Name == "users":
		return rpc.BadRequest("users is Debian's own group: byonas keeps it")
	case len(g.Primary) > 0:
		return rpc.BadRequest("%s is the own group of %s", name, strings.Join(g.Primary, ", "))
	}
	if used, err := m.usedBy("@"+name, name); err != nil {
		return err
	} else if len(used) > 0 {
		return rpc.BadRequest("share %s uses %s: take it out there first", strings.Join(used, ", "), name)
	}
	if out, err := m.run(ctx, nil, "delgroup", name); err != nil {
		return smbErr("delgroup", out, err)
	}
	m.Log.Info("group removed", "group", name)
	return nil
}

func handle[T any](fn func(context.Context, T) error) rpc.Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		a, err := decode[T](raw)
		if err != nil {
			return nil, err
		}
		if err := fn(ctx, a); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
}

// HandleAddAccount is smb.account.add.
func (m *Manager) HandleAddAccount() rpc.Handler { return handle(m.AddAccount) }

// HandleDeleteAccount is smb.account.delete.
func (m *Manager) HandleDeleteAccount() rpc.Handler {
	return handle(func(ctx context.Context, a UserArgs) error { return m.DeleteAccount(ctx, a.User) })
}

// HandleAddGroup is smb.group.add.
func (m *Manager) HandleAddGroup() rpc.Handler { return handle(m.AddGroup) }

// HandleSetMembers is smb.group.members.
func (m *Manager) HandleSetMembers() rpc.Handler { return handle(m.SetMembers) }

// HandleDeleteGroup is smb.group.delete.
func (m *Manager) HandleDeleteGroup() rpc.Handler {
	return handle(func(ctx context.Context, a GroupArgs) error { return m.DeleteGroup(ctx, a.Name) })
}

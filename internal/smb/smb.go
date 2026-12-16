package smb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/shares"
)

// User is an account that may get a Samba password: a regular Linux account
// (uid 1000 and up), or any account that has one already.
type User struct {
	Name     string `json:"name"`
	FullName string `json:"full_name,omitempty"`
	// Samba: the account has a Samba password; Disabled: it is switched off.
	Samba    bool `json:"samba"`
	Disabled bool `json:"disabled,omitempty"`
	// ShareOnly: it cannot log in on the machine (shell nologin): an
	// account for the shares, which byonas may remove.
	ShareOnly bool `json:"share_only,omitempty"`
}

// Group is a group whose files a share can be given: the users group, or
// one made for people (gid 1000 and up).
type Group struct {
	Name    string   `json:"name"`
	Members []string `json:"members"`
	// Primary are the members for whom it is the own group (in passwd),
	// which stay in it.
	Primary []string `json:"primary,omitempty"`
}

// Status is what smb.list returns.
type Status struct {
	// Installed: Samba is (testparm exists); Running: smbd runs.
	Installed bool `json:"installed"`
	Running   bool `json:"running"`
	// Fruit: the vfs module Time Machine needs is there
	// (samba-vfs-modules).
	Fruit bool `json:"fruit"`
	// CanSearch: this Samba can have byonasd search for Finder; Search is how
	// byonasd's index is.
	CanSearch bool    `json:"can_search"`
	Search    Search  `json:"search"`
	Shares    []Share `json:"shares"`
	Users     []User  `json:"users"`
	Groups    []Group `json:"groups"`
}

// Search is the state of the index behind Spotlight search.
type Search struct {
	// On: a share has the search on, so byonasd keeps an index.
	On bool `json:"on"`
	// Indexing: byonasd goes through the shares now; what it has passed can
	// be found already.
	Indexing bool  `json:"indexing,omitempty"`
	Files    int64 `json:"files"` // files and folders in the index
	// Updated is when the index last changed, or was last looked over.
	Updated *time.Time `json:"updated,omitempty"`
	// Quiet are mount points in the shares that send no news of changes: the
	// index goes through them every few hours.
	Quiet []string `json:"quiet,omitempty"`
	Error string   `json:"error,omitempty"`
}

// Manager reads and changes smb.conf and the Samba passwords.
type Manager struct {
	File      string // /etc/samba/smb.conf
	Passwd    string // /etc/passwd
	Testparm  string // /usr/bin/testparm: Samba counts as installed when it exists
	GroupFile string // /etc/group
	Fruit     string // glob of the fruit vfs module
	Mappings  string // what Samba's search for Macs needs to speak to Elasticsearch
	Proc      string // /proc
	Log       *slog.Logger

	// Search is the index behind Spotlight search, and Changed tells it that
	// the shares changed; nil without one.
	Search  func() Search
	Changed func()

	mu sync.Mutex
	// run runs a command with stdin and returns its output (stdout and
	// stderr); replaceable for tests.
	run func(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error)
}

// NewManager returns the Manager of this machine's Samba.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{File: "/etc/samba/smb.conf", Passwd: "/etc/passwd", Testparm: "/usr/bin/testparm", GroupFile: "/etc/group", Fruit: "/usr/lib/*/samba/vfs/fruit.so", Mappings: "/usr/share/samba/mdssvc/elasticsearch_mappings.json", Proc: "/proc", Log: log, run: run}
}

var errNotInstalled = rpc.Unavailable("Samba is not installed: apt install samba")

func run(ctx context.Context, stdin []byte, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errNotInstalled
	}
	return out.Bytes(), err
}

func readLines(file string) ([]string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s := strings.TrimSuffix(string(b), "\n")
	if s == "" {
		return nil, nil
	}
	return strings.Split(s, "\n"), nil
}

// read returns the lines of smb.conf, its sections and their shares
// (all sections but [global]).
func (m *Manager) read() ([]string, []section, []Share, error) {
	lines, err := readLines(m.File)
	if err != nil {
		return nil, nil, nil, err
	}
	secs := parse(lines)
	count := map[string]int{}
	for _, s := range secs {
		count[strings.ToLower(s.name)]++
	}
	list := make([]Share, len(secs))
	for i, s := range secs {
		list[i] = s.share()
		if count[strings.ToLower(s.name)] > 1 && list[i].Editable {
			list[i].Editable, list[i].Why = false, "there is more than one section with this name"
		}
	}
	return lines, secs, list, nil
}

// List returns the shares and the accounts.
func (m *Manager) List(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{Shares: []Share{}, Users: []User{}, Groups: []Group{}}
	if _, err := os.Stat(m.Testparm); err != nil {
		return st, nil
	}
	st.Installed = true
	out, _ := m.run(ctx, nil, "systemctl", "is-active", "smbd")
	st.Running = strings.TrimSpace(string(out)) == "active"
	_, _, list, err := m.read()
	if err != nil {
		return Status{}, err
	}
	for _, sh := range list {
		if strings.EqualFold(sh.Name, "global") {
			continue
		}
		if !sh.Special {
			if fi, err := os.Stat(sh.Path); err != nil || !fi.IsDir() {
				sh.Missing = true
			}
		}
		st.Shares = append(st.Shares, sh)
	}
	st.Users, err = m.users(ctx)
	if err != nil {
		return Status{}, err
	}
	if st.Groups, err = m.groups(); err != nil {
		return Status{}, err
	}
	st.Fruit = m.hasFruit()
	st.CanSearch = m.canSearch()
	if m.Search != nil {
		st.Search = m.Search()
	}
	return st, nil
}

func (m *Manager) canSearch() bool {
	_, err := os.Stat(m.Mappings)
	return err == nil
}

// SearchFolders returns the folders of the shares with Spotlight search on.
func (m *Manager) SearchFolders() ([]string, error) {
	if _, err := os.Stat(m.Testparm); err != nil {
		return nil, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, _, list, err := m.read()
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, sh := range list {
		if sh.Spotlight && strings.HasPrefix(sh.Path, "/") && !strings.Contains(sh.Path, "%") {
			folders = append(folders, filepath.Clean(sh.Path))
		}
	}
	return folders, nil
}

func (m *Manager) hasFruit() bool {
	found, _ := filepath.Glob(m.Fruit)
	return len(found) > 0
}

// groups reads the groups a share's files can be given: users (gid 100)
// and those from gid 1000 up to 60000, with their members, also those
// for whom it is the primary group. An account's own private group is
// left out.
func (m *Manager) groups() ([]Group, error) {
	b, err := os.ReadFile(m.GroupFile)
	if err != nil {
		return nil, err
	}
	primary := map[string][]string{} // gid: accounts
	if p, err := os.ReadFile(m.Passwd); err == nil {
		for l := range strings.SplitSeq(string(p), "\n") {
			if f := strings.Split(l, ":"); len(f) >= 7 {
				primary[f[3]] = append(primary[f[3]], f[0])
			}
		}
	}
	list := []Group{}
	for l := range strings.SplitSeq(string(b), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 4 {
			continue
		}
		gid, err := strconv.Atoi(f[2])
		if err != nil || gid != 100 && (gid < 1000 || gid >= 60000) {
			continue
		}
		g := Group{Name: f[0], Members: slices.Clone(primary[f[2]]), Primary: primary[f[2]]}
		for _, u := range strings.Split(f[3], ",") {
			if u != "" && !slices.Contains(g.Members, u) {
				g.Members = append(g.Members, u)
			}
		}
		if g.Members == nil {
			g.Members = []string{}
		}
		// The private group adduser makes for every account is no group of
		// people.
		if len(g.Members) == 1 && g.Members[0] == g.Name {
			continue
		}
		list = append(list, g)
	}
	return list, nil
}

// linuxUsers reads the regular accounts of passwd: uid 1000 up to 60000.
func linuxUsers(passwd string) ([]User, error) {
	b, err := os.ReadFile(passwd)
	if err != nil {
		return nil, err
	}
	var list []User
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Split(sc.Text(), ":")
		if len(f) < 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		if err != nil || uid < 1000 || uid >= 60000 {
			continue
		}
		full, _, _ := strings.Cut(f[4], ",")
		list = append(list, User{Name: f[0], FullName: full, ShareOnly: shareOnly(f[6])})
	}
	return list, nil
}

// parsePdbedit reads pdbedit -L -v: blocks with "Unix username:" and
// "Account Flags:" lines, D among the flags meaning disabled.
func parsePdbedit(out []byte) map[string]bool {
	accounts := map[string]bool{}
	var name string
	for l := range strings.SplitSeq(string(out), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch strings.TrimSpace(k) {
		case "Unix username":
			name = v
			accounts[name] = false
		case "Account Flags":
			if name != "" {
				accounts[name] = strings.Contains(strings.Trim(v, "[]"), "D")
			}
		}
	}
	return accounts
}

func (m *Manager) users(ctx context.Context) ([]User, error) {
	list, err := linuxUsers(m.Passwd)
	if err != nil {
		return nil, err
	}
	out, err := m.run(ctx, nil, "pdbedit", "-L", "-v")
	if err != nil {
		// An empty passdb is no error; anything else is.
		if len(bytes.TrimSpace(out)) > 0 {
			return nil, fmt.Errorf("pdbedit -L: %v: %s", err, strings.TrimSpace(string(out)))
		}
	}
	accounts := parsePdbedit(out)
	for i := range list {
		if d, ok := accounts[list[i].Name]; ok {
			list[i].Samba, list[i].Disabled = true, d
			delete(accounts, list[i].Name)
		}
	}
	// Accounts with a Samba password outside the regular range.
	var rest []string
	for n := range accounts {
		rest = append(rest, n)
	}
	slices.Sort(rest)
	for _, n := range rest {
		list = append(list, User{Name: n, Samba: true, Disabled: accounts[n]})
	}
	if list == nil {
		list = []User{}
	}
	return list, nil
}

var (
	shareName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,62}$`)
	userName  = regexp.MustCompile(`^@?[A-Za-z0-9_][A-Za-z0-9_.-]{0,63}$`)
)

func (m *Manager) checkShare(sh Share) error {
	if err := checkShare(sh); err != nil {
		return err
	}
	if sh.TimeMachine && !m.hasFruit() {
		return rpc.BadRequest("Time Machine needs Samba's fruit module, which is not installed: apt install samba-vfs-modules")
	}
	if sh.Spotlight && !m.canSearch() {
		return rpc.BadRequest("this Samba has no search for Macs: %s is missing", m.Mappings)
	}
	if sh.Group != "" {
		groups, err := m.groups()
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(groups, func(g Group) bool { return g.Name == sh.Group }) {
			return rpc.BadRequest("%s is not a group byonas gives files to: users, or a group made for people (gid 1000 and up, not the own group of an account)", sh.Group)
		}
	}
	return nil
}

func checkShare(sh Share) error {
	switch {
	case !shareName.MatchString(sh.Name) || strings.HasSuffix(sh.Name, " "):
		return rpc.BadRequest("a share name has letters, digits, space, . _ or -, up to 63, and starts with a letter or digit")
	case slices.Contains(special, strings.ToLower(sh.Name)):
		return rpc.BadRequest("%s is a name Samba keeps for itself", sh.Name)
	case strings.ContainsAny(sh.Comment, "\n\r\\%"):
		return rpc.BadRequest("the description cannot hold a line break, \\ or %%")
	case len(sh.Comment) > 200:
		return rpc.BadRequest("the description is at most 200 characters")
	case strings.Contains(sh.Path, "%"):
		return rpc.BadRequest("the folder cannot hold %%")
	case len(sh.Users) > 64:
		return rpc.BadRequest("name at most 64 users and groups")
	}
	if err := shares.CheckPath(sh.Path); err != nil {
		return err
	}
	switch {
	case sh.TimeMachine && sh.ReadOnly:
		return rpc.BadRequest("Time Machine needs to write: a read-only share cannot take backups")
	case sh.TimeMachine && sh.Spotlight:
		return rpc.BadRequest("a Time Machine share holds backups, which Spotlight search finds nothing in")
	case sh.TimeMachineMax != "" && !sh.TimeMachine:
		return rpc.BadRequest("a maximum size is for Time Machine")
	case sh.TimeMachineMax != "" && !maxSize.MatchString(sh.TimeMachineMax):
		return rpc.BadRequest("give the maximum size as a number with M, G or T, such as 500G")
	}
	for i, u := range sh.Users {
		if !userName.MatchString(u) {
			return rpc.BadRequest("%q is not an account or @group", u)
		}
		if slices.Contains(sh.Users[:i], u) {
			return rpc.BadRequest("%s is named twice", u)
		}
	}
	return nil
}

// change replaces the section of share name by repl (nil removes it; a new
// share is added at the end), has testparm check the result, and puts it in
// place; smbd then reads it again.
func (m *Manager) change(ctx context.Context, name string, isNew bool, repl []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := os.Stat(m.Testparm); err != nil {
		return errNotInstalled
	}
	lines, secs, list, err := m.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(s Share) bool { return strings.EqualFold(s.Name, name) })
	switch {
	case i >= 0 && isNew:
		return rpc.BadRequest("there is a share named %s already", list[i].Name)
	case i >= 0 && !list[i].Editable:
		return rpc.BadRequest("the section [%s] on line %d of %s is one byonas leaves alone (%s): change it there", list[i].Name, list[i].Line, m.File, list[i].Why)
	case i < 0 && !isNew:
		return rpc.BadRequest("there is no share named %s", name)
	}
	next := setGlobals(replace(lines, secs, i, repl))
	data := []byte(strings.Join(next, "\n") + "\n")

	mode := os.FileMode(0o644)
	if fi, err := os.Stat(m.File); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(m.File), ".byonas-smb-*.conf")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err == nil {
		err = tmp.Chmod(mode)
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if out, err := m.run(ctx, nil, "testparm", "-s", "--suppress-prompt", tmp.Name()); err != nil {
		var rpcErr *rpc.Error
		if errors.As(err, &rpcErr) {
			return err
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: "testparm refused the new smb.conf: " + lastLines(out, 4)}
	}
	if err := os.Rename(tmp.Name(), m.File); err != nil {
		return err
	}
	// smbd reads the file again within a minute anyway; this makes it now.
	// It fails when smbd does not run, which is no reason to fail here.
	m.run(ctx, nil, "smbcontrol", "smbd", "reload-config")
	after := parse(next)
	if slices.ContainsFunc(list, func(s Share) bool { return s.Spotlight }) || slices.ContainsFunc(after, func(s section) bool { return s.share().Spotlight }) {
		m.renewSearch(ctx)
	}
	if m.Changed != nil {
		m.Changed()
	}
	return nil
}

// renewSearch ends Samba's search processes: they read smb.conf only when they
// start, and live as long as a Mac is connected. Samba starts a new one at the
// next search.
func (m *Manager) renewSearch(ctx context.Context) {
	procs, _ := filepath.Glob(filepath.Join(m.Proc, "[0-9]*", "comm"))
	for _, p := range procs {
		if b, err := os.ReadFile(p); err == nil && strings.TrimSpace(string(b)) == "rpcd_mdssvc" {
			m.run(ctx, nil, "smbcontrol", filepath.Base(filepath.Dir(p)), "shutdown")
		}
	}
}

func lastLines(out []byte, n int) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "; ")
}

// SetArgs are the arguments of smb.set.
type SetArgs struct {
	New            bool     `json:"new"`
	Name           string   `json:"name"`
	Path           string   `json:"path"`
	Comment        string   `json:"comment"`
	Users          []string `json:"users"`
	ReadOnly       bool     `json:"read_only"`
	Browseable     bool     `json:"browseable"`
	Group          string   `json:"group"`
	TimeMachine    bool     `json:"time_machine"`
	TimeMachineMax string   `json:"time_machine_max"`
	Spotlight      bool     `json:"spotlight"`
}

// NameArgs are the arguments of smb.delete.
type NameArgs struct {
	Name string `json:"name"`
}

// PasswordArgs are the arguments of smb.password.
type PasswordArgs struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

// UserArgs are the arguments of smb.unuser.
type UserArgs struct {
	User string `json:"user"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleList is smb.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleSet is smb.set: it adds a share, or changes one byonas may edit.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SetArgs](raw)
	if err != nil {
		return nil, err
	}
	sh := Share{
		Name: strings.TrimSpace(a.Name), Path: a.Path, Comment: strings.TrimSpace(a.Comment), Users: a.Users, ReadOnly: a.ReadOnly, Browseable: a.Browseable,
		Group: a.Group, TimeMachine: a.TimeMachine, TimeMachineMax: strings.TrimSpace(a.TimeMachineMax), Spotlight: a.Spotlight,
	}
	if sh.Users == nil {
		sh.Users = []string{}
	}
	if err := m.checkShare(sh); err != nil {
		return nil, err
	}
	if err := m.change(ctx, sh.Name, a.New, format(sh)); err != nil {
		return nil, err
	}
	m.Log.Info("smb share set", "name", sh.Name, "path", sh.Path, "users", sh.Users, "read_only", sh.ReadOnly, "group", sh.Group, "time_machine", sh.TimeMachine, "spotlight", sh.Spotlight)
	return struct{}{}, nil
}

// HandleDelete is smb.delete: the share goes, the folder stays.
func (m *Manager) HandleDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	if a.Name == "" || strings.ContainsAny(a.Name, "[]\n") {
		return nil, rpc.BadRequest("name a share")
	}
	if err := m.change(ctx, a.Name, false, nil); err != nil {
		return nil, err
	}
	m.Log.Info("smb share removed", "name", a.Name)
	return struct{}{}, nil
}

// account returns the account name may be given a Samba password: a
// regular Linux account, or one that has a Samba password already.
func (m *Manager) account(ctx context.Context, name string) (User, error) {
	list, err := m.users(ctx)
	if err != nil {
		return User{}, err
	}
	i := slices.IndexFunc(list, func(u User) bool { return u.Name == name })
	if i < 0 {
		return User{}, rpc.BadRequest("%s is not an account byonas gives a Samba password: only regular accounts (uid 1000 and up)", name)
	}
	return list[i], nil
}

// HandlePassword is smb.password: it sets the Samba password of an account,
// adding the account to Samba when it has none, and switches it on.
func (m *Manager) HandlePassword(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[PasswordArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := checkPassword(a.Password); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.account(ctx, a.User); err != nil {
		return nil, err
	}
	pw := []byte(a.Password + "\n" + a.Password + "\n")
	if out, err := m.run(ctx, pw, "smbpasswd", "-s", "-a", a.User); err != nil {
		return nil, smbErr("smbpasswd -a", out, err)
	}
	if out, err := m.run(ctx, nil, "smbpasswd", "-e", a.User); err != nil {
		return nil, smbErr("smbpasswd -e", out, err)
	}
	m.Log.Info("samba password set", "user", a.User)
	return struct{}{}, nil
}

// HandleUnuser is smb.unuser: the account loses its Samba password; the
// Linux account stays as it is.
func (m *Manager) HandleUnuser(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[UserArgs](raw)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	u, err := m.account(ctx, a.User)
	if err != nil {
		return nil, err
	}
	if !u.Samba {
		return nil, rpc.BadRequest("%s has no Samba password", a.User)
	}
	if out, err := m.run(ctx, nil, "smbpasswd", "-x", a.User); err != nil {
		return nil, smbErr("smbpasswd -x", out, err)
	}
	m.Log.Info("samba password removed", "user", a.User)
	return struct{}{}, nil
}

func smbErr(what string, out []byte, err error) error {
	var rpcErr *rpc.Error
	if errors.As(err, &rpcErr) {
		return err
	}
	return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("%s: %s", what, lastLines(out, 3))}
}

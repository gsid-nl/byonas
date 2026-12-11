package shares

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Status is what shares.list returns.
type Status struct {
	// Installed: nfs-kernel-server is (exportfs exists); Running: its
	// service runs.
	Installed bool     `json:"installed"`
	Running   bool     `json:"running"`
	Exports   []Export `json:"exports"`
}

// Manager reads and changes the exports.
type Manager struct {
	File string // /etc/exports
	Dir  string // /etc/exports.d
	Log  *slog.Logger

	mu sync.Mutex
	// run runs a command and returns its output (stdout and stderr);
	// replaceable for tests.
	run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewManager returns the Manager of this machine's exports.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{File: "/etc/exports", Dir: "/etc/exports.d", Log: log, run: run}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, rpc.Unavailable("the NFS server is not installed: apt install nfs-kernel-server")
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

// read returns the exports of File, then those of the files in Dir.
func (m *Manager) read() ([]entry, []string, error) {
	lines, err := readLines(m.File)
	if err != nil {
		return nil, nil, err
	}
	all := parse(m.File, lines)
	others, _ := filepath.Glob(filepath.Join(m.Dir, "*.exports"))
	sort.Strings(others)
	for _, f := range others {
		l, err := readLines(f)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range parse(f, l) {
			e.Editable, e.Why = false, "written by "+f
			all = append(all, e)
		}
	}
	return all, lines, nil
}

// List returns the exports, and whether the server has them.
func (m *Manager) List(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, _, err := m.read()
	if err != nil {
		return Status{}, err
	}
	st := Status{Exports: []Export{}}
	active := map[string]bool{}
	out, err := m.run(ctx, "exportfs", "-s")
	var rpcErr *rpc.Error
	switch {
	case errors.As(err, &rpcErr):
		// Not installed: nothing is exported.
	case err != nil:
		return Status{}, fmt.Errorf("exportfs -s: %v: %s", err, strings.TrimSpace(string(out)))
	default:
		st.Installed = true
		for line := range strings.SplitSeq(string(out), "\n") {
			if f := strings.Fields(line); len(f) > 0 {
				active[strings.ReplaceAll(f[0], `\040`, " ")] = true
			}
		}
	}
	if st.Installed {
		out, _ := m.run(ctx, "systemctl", "is-active", "nfs-server")
		st.Running = strings.TrimSpace(string(out)) == "active"
	}
	for _, e := range entries {
		e.Active = active[e.Path]
		if fi, err := os.Stat(e.Path); err != nil || !fi.IsDir() {
			e.Missing = true
		}
		st.Exports = append(st.Exports, e.Export)
	}
	return st, nil
}

// forbidden are directories no NAS share should expose.
var forbidden = []string{"/etc", "/root", "/boot", "/proc", "/sys", "/dev", "/run", "/usr", "/bin", "/sbin", "/lib", "/var/lib/byonas"}

// CheckPath refuses a folder byonas will not share, over NFS or SMB.
func CheckPath(path string) error {
	if !strings.HasPrefix(path, "/") || filepath.Clean(path) != path || strings.ContainsAny(path, "\"#\\\n\r\t") {
		return rpc.BadRequest("the folder must be an absolute path, without \" # or \\")
	}
	if path == "/" {
		return rpc.BadRequest("the whole system cannot be shared")
	}
	for _, f := range forbidden {
		if path == f || strings.HasPrefix(path, f+"/") {
			return rpc.BadRequest("%s holds the system's own files: it cannot be shared", f)
		}
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return rpc.BadRequest("there is no folder %s", path)
	}
	return nil
}

func checkClients(clients []Client) error {
	if len(clients) == 0 || len(clients) > 32 {
		return rpc.BadRequest("name 1 to 32 clients")
	}
	var hosts []string
	for _, c := range clients {
		switch {
		case !ValidHost(c.Host):
			return rpc.BadRequest("%q is not a host, network or *", c.Host)
		case slices.Contains(hosts, c.Host):
			return rpc.BadRequest("%s is named twice", c.Host)
		case c.Access != "rw" && c.Access != "ro":
			return rpc.BadRequest("access is rw or ro")
		case c.Writes != "sync" && c.Writes != "async":
			return rpc.BadRequest("writes are sync or async")
		case !slices.Contains([]string{"root_squash", "no_root_squash", "all_squash"}, c.Squash):
			return rpc.BadRequest("squash is root_squash, no_root_squash or all_squash")
		}
		for _, o := range c.Other {
			if !keptOption.MatchString(o) {
				return rpc.BadRequest("unknown option %q", o)
			}
		}
		hosts = append(hosts, c.Host)
	}
	return nil
}

// change replaces the export of path in File by line, or removes it when
// line is "", then makes the server follow the file.
func (m *Manager) change(ctx context.Context, path, line string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	entries, lines, err := m.read()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(entries, func(e entry) bool { return e.Path == path })
	switch {
	case i >= 0 && entries[i].File != m.File:
		return rpc.BadRequest("%s is shared by %s; byonas leaves that file alone", path, entries[i].File)
	case i >= 0 && !entries[i].Editable:
		return rpc.BadRequest("line %d of %s shares %s in a way byonas would not write back as it is (%s): change it there", entries[i].Line, m.File, path, entries[i].Why)
	case i < 0 && line == "":
		return rpc.BadRequest("%s is not shared", path)
	}

	next := slices.Clone(lines)
	switch {
	case i < 0:
		next = append(next, line)
	case line == "":
		next = slices.Delete(next, entries[i].first, entries[i].last+1)
	default:
		next = slices.Replace(next, entries[i].first, entries[i].last+1, line)
	}
	old, err := os.ReadFile(m.File)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeFile(m.File, []byte(strings.Join(next, "\n")+"\n")); err != nil {
		return err
	}
	if out, err := m.run(ctx, "exportfs", "-ra"); err != nil {
		// Put the old file back, and the server with it.
		restoreErr := writeFile(m.File, old)
		m.run(ctx, "exportfs", "-ra")
		if restoreErr != nil {
			return fmt.Errorf("exportfs refused the new %s (%s), and putting the old one back failed: %v", m.File, strings.TrimSpace(string(out)), restoreErr)
		}
		var rpcErr *rpc.Error
		if errors.As(err, &rpcErr) {
			return err
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: strings.TrimSpace(string(out))}
	}
	return nil
}

// writeFile replaces file atomically, keeping its mode (0644 when new).
func writeFile(file string, data []byte) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-exports-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// SetArgs are the arguments of shares.set.
type SetArgs struct {
	Path    string   `json:"path"`
	Clients []Client `json:"clients"`
}

// PathArgs are the arguments of shares.delete.
type PathArgs struct {
	Path string `json:"path"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleList is shares.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleSet is shares.set: it shares a folder, or changes who may use it.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SetArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := CheckPath(a.Path); err != nil {
		return nil, err
	}
	for i := range a.Clients {
		if a.Clients[i].Other == nil {
			a.Clients[i].Other = []string{}
		}
	}
	if err := checkClients(a.Clients); err != nil {
		return nil, err
	}
	line := formatLine(a.Path, a.Clients)
	if err := m.change(ctx, a.Path, line); err != nil {
		return nil, err
	}
	m.Log.Info("share set", "line", line)
	return struct{}{}, nil
}

// HandleDelete is shares.delete: the folder is no longer shared.
func (m *Manager) HandleDelete(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[PathArgs](raw)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(a.Path, "/") || filepath.Clean(a.Path) != a.Path {
		return nil, rpc.BadRequest("the folder must be an absolute path")
	}
	if err := m.change(ctx, a.Path, ""); err != nil {
		return nil, err
	}
	m.Log.Info("share removed", "path", a.Path)
	return struct{}{}, nil
}

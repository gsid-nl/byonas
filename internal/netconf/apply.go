package netconf

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Pending is a network change that waits for confirmation.
type Pending struct {
	Interface string `json:"interface"`
	Deadline  int64  `json:"deadline"` // unix seconds; after it the old setup comes back
	// Failed is the end of what loading the change printed, when it
	// failed.
	Failed string `json:"failed,omitempty"`
}

// pendingState is what the state directory keeps of a pending change.
type pendingState struct {
	Interface string `json:"interface"`
	Deadline  int64  `json:"deadline"`
	TokenHash string `json:"token_hash"`
}

// The transient units that load a change and take it back. Being systemd
// timers, the rollback happens also when byonasd stops or restarts.
const (
	applyUnit    = "byonas-net-apply"
	rollbackUnit = "byonas-net-rollback"
)

func (m *Manager) dir() string { return filepath.Join(m.StateDir, "pending") }

func (m *Manager) state() *pendingState {
	b, err := os.ReadFile(filepath.Join(m.dir(), "pending.json"))
	if err != nil {
		return nil
	}
	var p pendingState
	if json.Unmarshal(b, &p) != nil {
		return nil
	}
	return &p
}

func (m *Manager) pending() *Pending {
	p := m.state()
	if p == nil {
		return nil
	}
	pd := &Pending{Interface: p.Interface, Deadline: p.Deadline}
	if st, err := os.ReadFile(filepath.Join(m.dir(), "apply.status")); err == nil && strings.TrimSpace(string(st)) != "0" {
		out, _ := os.ReadFile(filepath.Join(m.dir(), "apply.log"))
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		pd.Failed = strings.Join(lines[max(0, len(lines)-4):], "\n")
		if pd.Failed == "" {
			pd.Failed = "exit status " + strings.TrimSpace(string(st))
		}
	}
	return pd
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// writeKeepMode replaces file atomically, keeping its mode (mode when new).
func writeKeepMode(file string, data []byte, mode os.FileMode) error {
	if fi, err := os.Stat(file); err == nil {
		mode = fi.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-*")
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
	return os.Rename(tmp.Name(), file)
}

// planFile is one file a change writes: data, or nil when the file goes.
type planFile struct {
	path string
	data []byte
	mode os.FileMode // of a new file; 0644 when 0
}

// plan is one change of the network files: what goes in them, the
// command line that loads them, and the lines that load the old files
// again once they are back. In both, {old} and {new} stand for copies of
// the first file as it was (empty when it is new) and as it becomes.
type plan struct {
	iface   string // what the change is about: a port or a bond
	files   []planFile
	apply   string
	restore []string
}

// oneFile is the plan of a change of a single file.
func oneFile(iface, path string, data []byte, mode os.FileMode, apply string, restore []string) plan {
	return plan{iface: iface, files: []planFile{{path, data, mode}}, apply: apply, restore: restore}
}

// change writes the files of p, keeps what was there for the rollback,
// arms the rollback for Window from now and has p.apply run after Delay.
// It returns the token that confirms the change.
func (m *Manager) change(ctx context.Context, p plan) (SetResult, error) {
	iface := p.iface
	dir := m.dir()
	if err := os.RemoveAll(dir); err != nil {
		return SetResult{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SetResult{}, err
	}
	var sh strings.Builder
	fmt.Fprintf(&sh, "#!/bin/sh\n# byonas: the network setup of %s as it was before a change nobody confirmed.\n", iface)
	var copies *strings.Replacer
	for i, f := range p.files {
		old, err := os.ReadFile(f.path)
		existed := err == nil
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return SetResult{}, err
		}
		oldCopy, newCopy := filepath.Join(dir, fmt.Sprintf("old.%d", i)), filepath.Join(dir, fmt.Sprintf("new.%d", i))
		if err := os.WriteFile(oldCopy, old, 0o600); err != nil {
			return SetResult{}, err
		}
		if err := os.WriteFile(newCopy, f.data, 0o600); err != nil {
			return SetResult{}, err
		}
		if i == 0 {
			copies = strings.NewReplacer("{old}", quote(oldCopy), "{new}", quote(newCopy))
		}
		if existed {
			fi, err := os.Stat(f.path)
			if err != nil {
				return SetResult{}, err
			}
			fmt.Fprintf(&sh, "install -m %04o %s %s\n", fi.Mode().Perm(), quote(oldCopy), quote(f.path))
		} else {
			fmt.Fprintf(&sh, "rm -f %s\n", quote(f.path))
		}
	}
	for _, r := range p.restore {
		sh.WriteString(copies.Replace(r) + "\n")
	}
	fmt.Fprintf(&sh, "systemctl stop %s.timer %s.timer 2>/dev/null\nrm -rf %s\n", applyUnit, rollbackUnit, quote(dir))
	restore := filepath.Join(dir, "restore.sh")
	if err := os.WriteFile(restore, []byte(sh.String()), 0o700); err != nil {
		return SetResult{}, err
	}

	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return SetResult{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	deadline := m.now().Add(m.Window).Unix()
	st, _ := json.Marshal(pendingState{Interface: iface, Deadline: deadline, TokenHash: hash(token)})
	if err := os.WriteFile(filepath.Join(dir, "pending.json"), st, 0o600); err != nil {
		return SetResult{}, err
	}

	// Leftovers of an earlier change would make systemd-run refuse.
	m.run(ctx, "systemctl", "stop", applyUnit+".timer", rollbackUnit+".timer")
	m.run(ctx, "systemctl", "reset-failed", applyUnit+".service", rollbackUnit+".service")

	fail := func(err error) (SetResult, error) {
		m.run(ctx, "systemctl", "stop", applyUnit+".timer", rollbackUnit+".timer")
		if _, rerr := m.run(ctx, "/bin/sh", restore); rerr != nil {
			return SetResult{}, fmt.Errorf("%v; putting the old setup back failed too: %v", err, rerr)
		}
		return SetResult{}, &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	for _, f := range p.files {
		mode := f.mode
		if mode == 0 {
			mode = 0o644
		}
		var err error
		if f.data == nil {
			if err = os.Remove(f.path); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		} else {
			err = writeKeepMode(f.path, f.data, mode)
		}
		if err != nil {
			return fail(err)
		}
	}
	// KillMode=process: a DHCP client that ifup starts lives on after
	// the unit ends.
	timer := func(unit string, after string, accuracy string, args ...string) error {
		a := append([]string{"--unit=" + unit, "--on-active=" + after, "--timer-property=AccuracySec=" + accuracy, "--property=KillMode=process", "--collect", "--quiet"}, args...)
		_, err := m.run(ctx, "systemd-run", a...)
		return err
	}
	if err := timer(rollbackUnit, fmt.Sprintf("%ds", int(m.Window.Seconds())), "1s", "/bin/sh", restore); err != nil {
		return fail(fmt.Errorf("arming the rollback: %v", err))
	}
	// What loading prints and how it ends is kept, for the page to show.
	apply := fmt.Sprintf("exec >%s 2>&1\n%s\necho $? >%s", quote(filepath.Join(dir, "apply.log")), copies.Replace(p.apply), quote(filepath.Join(dir, "apply.status")))
	if err := timer(applyUnit, fmt.Sprintf("%dms", m.Delay.Milliseconds()), "100ms", "/bin/sh", "-c", apply); err != nil {
		return fail(fmt.Errorf("loading the change: %v", err))
	}
	return SetResult{Token: token, Deadline: deadline}, nil
}

// confirm keeps the pending change, when token is its token.
func (m *Manager) confirm(ctx context.Context, token string) error {
	p := m.state()
	if p == nil {
		return rpc.BadRequest("%s: it may have been taken back already", errNoPending)
	}
	if token == "" || subtle.ConstantTimeCompare([]byte(hash(token)), []byte(p.TokenHash)) != 1 {
		return rpc.BadRequest("that is not the token of the waiting change")
	}
	// Only what was loaded, and worked, can be kept: else the rollback
	// would be gone before anyone saw the change work.
	if _, err := os.Stat(filepath.Join(m.dir(), "apply.status")); err != nil {
		return rpc.BadRequest("the change is not loaded yet: try again in a moment")
	}
	if pd := m.pending(); pd != nil && pd.Failed != "" {
		return rpc.BadRequest("loading the change failed, so it cannot be kept: undo it, or wait for the old setup to come back")
	}
	if _, err := m.run(ctx, "systemctl", "stop", rollbackUnit+".timer"); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "stopping the rollback: " + err.Error()}
	}
	// The rollback may have started just before it was stopped.
	if m.state() == nil {
		return rpc.BadRequest("too late: the old setup is back")
	}
	return os.RemoveAll(m.dir())
}

// undo puts the old setup back now.
func (m *Manager) undo(ctx context.Context) error {
	m.run(ctx, "systemctl", "stop", applyUnit+".timer", rollbackUnit+".timer")
	if out, err := m.run(ctx, "/bin/sh", filepath.Join(m.dir(), "restore.sh")); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("putting the old setup back: %v %s", err, strings.TrimSpace(string(out)))}
	}
	return nil
}

// Recover runs at start: a change still pending while its rollback timer
// is gone (the machine restarted before anyone confirmed) is taken back.
func (m *Manager) Recover(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state() == nil {
		return
	}
	out, _ := m.run(ctx, "systemctl", "is-active", rollbackUnit+".timer")
	if strings.TrimSpace(string(out)) == "active" {
		return
	}
	m.Log.Warn("an unconfirmed network change outlived its rollback timer; taking it back")
	if err := m.undo(ctx); err != nil {
		m.Log.Error("taking back the network change", "err", err)
	}
}

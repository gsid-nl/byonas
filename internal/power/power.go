// Package power says what the power button does. systemd-logind handles a
// press (HandlePowerKey); byonas sets it in a drop-in of its own and leaves
// logind.conf alone.
package power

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
	"strings"
	"sync"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// DropIn is byonas's logind drop-in. It sorts late, so a setting in
// logind.conf or an earlier drop-in does not win over it.
const DropIn = "/etc/systemd/logind.conf.d/90-byonas-power.conf"

// Actions are what a press may do: logind's own names. poweroff is
// logind's default.
var Actions = []string{"poweroff", "reboot", "ignore"}

// Status is what power.status returns.
type Status struct {
	// Action is what a short press does now, as logind says.
	Action string `json:"action"`
	// Set is what byonas's drop-in sets, "" when there is none.
	Set string `json:"set,omitempty"`
}

// SetArgs are the arguments of power.set.
type SetArgs struct {
	Action string `json:"action"`
}

// Manager reads and sets the power button.
type Manager struct {
	DropIn string
	Log    *slog.Logger
	mu     sync.Mutex
	run    func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{DropIn: DropIn, Log: log, run: run}
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// current asks logind what a press does: busctl answers `s "poweroff"`.
func (m *Manager) current(ctx context.Context) (string, error) {
	out, err := m.run(ctx, "busctl", "get-property", "org.freedesktop.login1", "/org/freedesktop/login1",
		"org.freedesktop.login1.Manager", "HandlePowerKey")
	if err != nil {
		return "", &rpc.Error{Code: rpc.CodeFailed, Message: "asking logind: " + strings.TrimSpace(string(out))}
	}
	f := strings.Fields(string(out))
	if len(f) != 2 || f[0] != "s" {
		return "", fmt.Errorf("logind answered %q", strings.TrimSpace(string(out)))
	}
	return strings.Trim(f[1], `"`), nil
}

// readSet returns the HandlePowerKey of byonas's drop-in.
func readSet(file string) (string, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	set := ""
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && strings.TrimSpace(k) == "HandlePowerKey" {
			set = strings.TrimSpace(v)
		}
	}
	return set, nil
}

// Status returns what a press does and what byonas set.
func (m *Manager) Status(ctx context.Context) (Status, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	action, err := m.current(ctx)
	if err != nil {
		return Status{}, err
	}
	set, err := readSet(m.DropIn)
	if err != nil {
		return Status{}, err
	}
	return Status{Action: action, Set: set}, nil
}

// Set writes the drop-in, has logind read its config again, and checks
// that logind now does what was asked.
func (m *Manager) Set(ctx context.Context, a SetArgs) error {
	if !slices.Contains(Actions, a.Action) {
		return rpc.BadRequest("the power button can do %s, not %q", strings.Join(Actions, ", "), a.Action)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	data := "# Written by byonas (System > Power): what a short press on the power button does.\n" +
		"[Login]\nHandlePowerKey=" + a.Action + "\n"
	if err := writeFile(m.DropIn, []byte(data)); err != nil {
		return err
	}
	if out, err := m.run(ctx, "systemctl", "reload", "systemd-logind"); err != nil {
		return &rpc.Error{Code: rpc.CodeFailed, Message: "logind did not read the change: " + strings.TrimSpace(string(out))}
	}
	now, err := m.current(ctx)
	if err != nil {
		return err
	}
	if now != a.Action {
		return &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf("logind still says %s: a file in %s that sorts after %s sets HandlePowerKey too",
			now, filepath.Dir(m.DropIn), filepath.Base(m.DropIn))}
	}
	m.Log.Info("power button set", "action", a.Action)
	return nil
}

// writeFile replaces file atomically, readable by all as logind's own
// config is.
func writeFile(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".byonas-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// HandleStatus is power.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	var a struct{}
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	return m.Status(ctx)
}

// HandleSet is power.set.
func (m *Manager) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	var a SetArgs
	if err := rpc.DecodeArgs(raw, &a); err != nil {
		return nil, err
	}
	if err := m.Set(ctx, a); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

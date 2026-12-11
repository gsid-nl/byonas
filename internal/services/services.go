// Package services shows the systemd services a NAS depends on, and every
// unit that failed, and starts, restarts or stops the ones that are safe to
// touch from a web page. It asks systemctl and journalctl, in their
// machine-readable forms.
package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// KnownUnit is a unit byonas shows when it exists.
type KnownUnit struct {
	Unit, Role string
	Actions    []string // nil: nothing may be done to it here
}

// Known are the units byonas shows when they exist, in this order, with
// what they are for in a NAS and what may be done to them.
var Known = []KnownUnit{
	{"byonasd.service", "byonas: the part that runs as root", nil},
	{"byonas-web.service", "byonas: this web interface", nil},
	{"byonas-snapshots.timer", "byonas: automatic snapshots, every hour", nil},
	{"zfs-zed.service", "ZFS events: mails pool problems and scrub results", all},
	{"smartmontools.service", "Watches the disks' SMART health and mails problems", all},
	{"mdmonitor.service", "Watches RAID arrays and mails problems", all},
	{"nfs-server.service", "NFS shares", all},
	{"smbd.service", "SMB shares", all},
	{"docker.service", "Docker: runs the apps", all},
	{"ssh.service", "SSH logins", []string{"start", "restart"}}, // stopped, it can lock you out
	{"cron.service", "Runs scheduled jobs, such as the monthly scrub", all},
	{"systemd-timesyncd.service", "Keeps the clock right", all},
	{"chrony.service", "Keeps the clock right", all},
	{"unattended-upgrades.service", "Installs security updates by itself", all},
}

var all = []string{"start", "restart", "stop"}

// Service is a unit as the page shows it.
type Service struct {
	Unit        string `json:"unit"`
	Description string `json:"description"`
	Role        string `json:"role,omitempty"` // what it is for in a NAS
	Active      string `json:"active"`         // active, inactive, failed, activating, ...
	Sub         string `json:"sub"`            // running, exited, dead, waiting, ...
	Enabled     string `json:"enabled"`        // enabled, disabled, static, masked, ...
	Since       int64  `json:"since,omitempty"`
	Result      string `json:"result,omitempty"` // why it failed: exit-code, signal, ...
	// Actions are what may be done to it here: start, restart, stop.
	Actions []string `json:"actions"`
}

// Manager reads and changes services.
type Manager struct {
	Log *slog.Logger
	run func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager { return &Manager{Log: log, run: run} }

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "SYSTEMD_PAGER=", "SYSTEMD_COLORS=0"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	if err != nil && errOut.Len() > 0 {
		err = errors.New(strings.TrimSpace(errOut.String()))
	}
	return out.Bytes(), err
}

// parseShow reads the output of systemctl show for several units: one
// block of Key=value lines per unit, blank lines between them.
func parseShow(out []byte) []map[string]string {
	var blocks []map[string]string
	cur := map[string]string{}
	for l := range strings.SplitSeq(string(out), "\n") {
		if strings.TrimSpace(l) == "" {
			if len(cur) > 0 {
				blocks = append(blocks, cur)
				cur = map[string]string{}
			}
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok {
			cur[k] = v
		}
	}
	if len(cur) > 0 {
		blocks = append(blocks, cur)
	}
	return blocks
}

// failed returns the units systemd lists as failed.
func (m *Manager) failed(ctx context.Context) ([]string, error) {
	out, err := m.run(ctx, "systemctl", "list-units", "--state=failed", "--plain", "--no-legend", "--no-pager", "--all")
	if err != nil {
		return nil, err
	}
	var units []string
	for l := range strings.SplitSeq(string(out), "\n") {
		if f := strings.Fields(l); len(f) > 0 && validUnit(f[0]) {
			units = append(units, f[0])
		}
	}
	return units, nil
}

// List returns the known services that exist here, then every other
// failed unit.
func (m *Manager) List(ctx context.Context) ([]Service, error) {
	failed, err := m.failed(ctx)
	if err != nil {
		return nil, err
	}
	units := make([]string, 0, len(Known)+len(failed))
	for _, k := range Known {
		units = append(units, k.Unit)
	}
	for _, f := range failed {
		if !slices.Contains(units, f) {
			units = append(units, f)
		}
	}
	args := append([]string{"show", "--timestamp=unix", "--no-pager",
		"-p", "Id,Description,LoadState,ActiveState,SubState,UnitFileState,ActiveEnterTimestamp,Result"}, units...)
	out, err := m.run(ctx, "systemctl", args...)
	if err != nil {
		return nil, err
	}
	list := []Service{}
	for _, b := range parseShow(out) {
		if b["LoadState"] == "not-found" || b["Id"] == "" {
			continue
		}
		s := Service{
			Unit: b["Id"], Description: b["Description"], Active: b["ActiveState"], Sub: b["SubState"],
			Enabled: b["UnitFileState"], Actions: actions(b["Id"]),
		}
		if b["Result"] != "success" {
			s.Result = b["Result"]
		}
		if ts, ok := strings.CutPrefix(b["ActiveEnterTimestamp"], "@"); ok && s.Active == "active" {
			s.Since, _ = strconv.ParseInt(ts, 10, 64)
		}
		for _, k := range Known {
			if k.Unit == s.Unit {
				s.Role = k.Role
			}
		}
		list = append(list, s)
	}
	return list, nil
}

// actions are what may be done to a unit: those of a known unit, start
// and restart for any other one (it is listed because it failed).
func actions(unit string) []string {
	for _, k := range Known {
		if k.Unit == unit {
			if k.Actions == nil {
				return []string{}
			}
			return k.Actions
		}
	}
	if strings.HasSuffix(unit, ".service") {
		return []string{"start", "restart"}
	}
	return []string{}
}

var unitPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._:\\-]*\.(service|timer|socket|mount|path|target|automount|swap|scope|slice)$`)

func validUnit(u string) bool { return len(u) <= 256 && unitPattern.MatchString(u) }

// allowed checks that unit is shown here (known, or failed now), and
// that action may be done to it.
func (m *Manager) allowed(ctx context.Context, unit, action string) error {
	if !validUnit(unit) {
		return rpc.BadRequest("%q is not a unit name", unit)
	}
	known := slices.ContainsFunc(Known, func(k KnownUnit) bool { return k.Unit == unit })
	if !known {
		failed, err := m.failed(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(failed, unit) {
			return rpc.BadRequest("byonas only handles the services it shows: %s is not one", unit)
		}
	}
	if action != "" && !slices.Contains(actions(unit), action) {
		return rpc.BadRequest("%s cannot be %s from here", unit, map[string]string{"start": "started", "restart": "restarted", "stop": "stopped"}[action])
	}
	return nil
}

// Do starts, restarts or stops a unit, and waits for systemd to say how
// that went.
func (m *Manager) Do(ctx context.Context, unit, action string) error {
	if action != "start" && action != "restart" && action != "stop" {
		return rpc.BadRequest("the action is start, restart or stop")
	}
	if err := m.allowed(ctx, unit, action); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if _, err := m.run(ctx, "systemctl", action, unit); err != nil {
		if ctx.Err() != nil {
			return &rpc.Error{Code: rpc.CodeFailed, Message: unit + " did not finish its " + action + " within 90 seconds"}
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	m.Log.Info("service "+action, "unit", unit)
	return nil
}

// Logs returns the last lines of a unit's journal.
func (m *Manager) Logs(ctx context.Context, unit string, lines int) (string, error) {
	if err := m.allowed(ctx, unit, ""); err != nil {
		return "", err
	}
	if lines <= 0 || lines > 1000 {
		lines = 100
	}
	out, err := m.run(ctx, "journalctl", "-u", unit, "-n", strconv.Itoa(lines), "--no-pager", "-o", "short-iso", "-q")
	if err != nil {
		return "", &rpc.Error{Code: rpc.CodeFailed, Message: err.Error()}
	}
	return string(out), nil
}

// ActionArgs are the arguments of services.action.
type ActionArgs struct {
	Unit   string `json:"unit"`
	Action string `json:"action"`
}

// LogsArgs are the arguments of services.logs.
type LogsArgs struct {
	Unit  string `json:"unit"`
	Lines int    `json:"lines"`
}

// Logs is what services.logs returns.
type Logs struct {
	Text string `json:"text"`
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleList is services.list.
func (m *Manager) HandleList(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return m.List(ctx)
}

// HandleAction is services.action.
func (m *Manager) HandleAction(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[ActionArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := m.Do(ctx, a.Unit, a.Action); err != nil {
		return nil, err
	}
	return struct{}{}, nil
}

// HandleLogs is services.logs.
func (m *Manager) HandleLogs(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[LogsArgs](raw)
	if err != nil {
		return nil, err
	}
	text, err := m.Logs(ctx, a.Unit, a.Lines)
	if err != nil {
		return nil, err
	}
	return Logs{Text: text}, nil
}

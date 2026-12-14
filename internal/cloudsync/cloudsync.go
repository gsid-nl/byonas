// Package cloudsync keeps folders on the NAS in step with Google Drive,
// Dropbox and OneDrive, through rclone as Debian ships it.
//
// byonas keeps its settings where rclone and systemd keep them: the
// accounts in /etc/rclone/rclone.conf, each task as a systemd service and
// timer that run rclone, so the tasks keep running without byonas and
// systemctl shows them. byonas's own list of tasks, /etc/byonas/cloudsync.json,
// is what the units are written from. rclone logs JSON with its progress
// every 5 seconds to the journal, where byonas reads how a run goes.
//
// Units someone wrote by hand that run rclone are shown too, as set up by
// hand: byonas starts them on request but does not change them.
package cloudsync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Where the pieces are.
const (
	ConfigFile = "/etc/rclone/rclone.conf"
	TaskFile   = "/etc/byonas/cloudsync.json"
	UnitDir    = "/etc/systemd/system"
	UnitPrefix = "byonas-sync-"
	Rclone     = "/usr/bin/rclone"
	marker     = "# Written by byonas"
)

// Status is what cloudsync.status returns.
type Status struct {
	// Installed: rclone is there.
	Installed bool              `json:"installed"`
	Accounts  []Account         `json:"accounts"`
	Tasks     []TaskStatus      `json:"tasks"`
	Providers map[string]string `json:"providers"`
	Every     []int             `json:"every"`
	// UsagePending: rclone about is being asked in the background; the
	// page asks again in a moment for the numbers.
	UsagePending bool `json:"usage_pending,omitempty"`
}

// Account is one remote in rclone.conf.
type Account struct {
	Name string `json:"name"`
	Type string `json:"type"`
	// Provider is what the page calls the type.
	Provider string `json:"provider"`
	// OwnApp: the account logs in through an OAuth app of its own
	// (client_id), not rclone's shared one.
	OwnApp bool   `json:"own_app"`
	Usage  *Usage `json:"usage,omitempty"`
	// Error: rclone could not reach the account, often because its
	// login expired.
	Error  string   `json:"error,omitempty"`
	UsedBy []string `json:"used_by"`
}

// Usage is rclone about: the space of the account, in bytes.
type Usage struct {
	Total   int64 `json:"total,omitempty"`
	Used    int64 `json:"used,omitempty"`
	Free    int64 `json:"free,omitempty"`
	Trashed int64 `json:"trashed,omitempty"`
}

// TaskStatus is a task and how its runs go.
type TaskStatus struct {
	Task
	// Unit is the systemd service that runs it.
	Unit string `json:"unit"`
	// Manual: someone wrote the unit by hand. Only Unit, Description,
	// Commands and the run fields are set.
	Manual      bool       `json:"manual"`
	Description string     `json:"description,omitempty"`
	Commands    [][]string `json:"commands,omitempty"`
	Schedule    string     `json:"schedule"`
	// Scheduled: its timer is on.
	Scheduled bool `json:"scheduled"`
	Running   bool `json:"running"`
	// Started and Ended are the current or last run since the NAS
	// started, as Unix times.
	Started int64 `json:"started,omitempty"`
	Ended   int64 `json:"ended,omitempty"`
	// Result of the last run: success or failed.
	Result string `json:"result,omitempty"`
	Next   int64  `json:"next,omitempty"`
	// Progress of the run going on; Last is the total of the last run.
	Progress *Progress `json:"progress,omitempty"`
	Last     *Progress `json:"last,omitempty"`
	Error    string    `json:"error,omitempty"`
}

// Progress is rclone's stats.
type Progress struct {
	// Step is the run of rclone a task is at, Steps how many it has: a
	// task both ways copies down, then up.
	Step           int      `json:"step"`
	Steps          int      `json:"steps"`
	Bytes          int64    `json:"bytes"`
	TotalBytes     int64    `json:"total_bytes"`
	Transfers      int64    `json:"transfers"`
	TotalTransfers int64    `json:"total_transfers"`
	Checks         int64    `json:"checks"`
	TotalChecks    int64    `json:"total_checks"`
	Deletes        int64    `json:"deletes"`
	Errors         int64    `json:"errors"`
	Speed          float64  `json:"speed"`
	ETA            *float64 `json:"eta,omitempty"`
	Elapsed        float64  `json:"elapsed"`
	Current        []string `json:"current,omitempty"`
}

// Manager reads and changes the cloud sync.
type Manager struct {
	Log *slog.Logger
	mu  sync.Mutex

	aboutMu    sync.Mutex
	about      map[string]aboutEntry
	refreshing chan struct{}
}

type aboutEntry struct {
	at    time.Time
	usage *Usage
	err   string
}

// NewManager returns the Manager of this machine.
func NewManager(log *slog.Logger) *Manager {
	return &Manager{Log: log, about: map[string]aboutEntry{}}
}

func command(ctx context.Context, stdin []byte, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "SYSTEMD_PAGER=", "SYSTEMD_COLORS=0"}
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	err := cmd.Run()
	if err != nil {
		if msg := lastLine(errOut.String()); msg != "" {
			err = errors.New(msg)
		}
	}
	return out.String(), err
}

// lastLine is the last line of rclone's or systemctl's complaint, without
// rclone's time stamp and level.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if i := strings.Index(l, " ERROR : "); i >= 0 {
		l = l[i+len(" ERROR : "):]
	}
	if i := strings.Index(l, " CRITICAL: "); i >= 0 {
		l = l[i+len(" CRITICAL: "):]
	}
	if i := strings.Index(l, "Failed to "); i > 0 && strings.HasPrefix(l, "20") {
		l = l[i:]
	}
	return l
}

func (m *Manager) rclone(ctx context.Context, args ...string) (string, error) {
	return command(ctx, nil, Rclone, append(args, "--config", ConfigFile)...)
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	return command(ctx, nil, "systemctl", args...)
}

func (m *Manager) accounts() []account {
	data, err := os.ReadFile(ConfigFile)
	if err != nil {
		return nil
	}
	return readAccounts(string(data))
}

func (m *Manager) tasks() ([]Task, error) {
	data, err := os.ReadFile(TaskFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseTasks(data)
}

func (m *Manager) saveTasks(tasks []Task) error {
	data, err := json.MarshalIndent(struct {
		Tasks []Task `json:"tasks"`
	}{tasks}, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(TaskFile, append(data, '\n'), 0o644)
}

// manualUnit is a unit someone wrote by hand that runs rclone.
type manualUnit struct {
	unit     string
	commands [][]string
}

func (m *Manager) manualUnits() []manualUnit {
	files, _ := filepath.Glob(filepath.Join(UnitDir, "*.service"))
	var list []manualUnit
	for _, f := range files {
		name := filepath.Base(f)
		if strings.HasPrefix(name, UnitPrefix) {
			continue
		}
		info, err := os.Lstat(f)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 64*1024 {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if cmds := execLines(string(data)); runsRclone(cmds) {
			list = append(list, manualUnit{unit: name, commands: cmds})
		}
	}
	return list
}

// Status returns the accounts and tasks; with usage, also how full each
// account is.
func (m *Manager) Status(ctx context.Context, usage bool) (Status, error) {
	st := Status{
		Installed: exists(Rclone), Accounts: []Account{}, Tasks: []TaskStatus{},
		Providers: Providers, Every: slices.Sorted(maps.Keys(Every)),
	}
	tasks, err := m.tasks()
	if err != nil {
		return st, err
	}
	manual := m.manualUnits()
	accounts := m.accounts()
	for _, a := range accounts {
		acc := Account{Name: a.name, Type: a.kind, Provider: Providers[a.kind], OwnApp: a.ownApp, UsedBy: usedBy(a.name, tasks, manual)}
		if acc.Provider == "" {
			acc.Provider = a.kind
		}
		st.Accounts = append(st.Accounts, acc)
	}
	if usage && st.Installed {
		st.UsagePending = m.fillUsage(st.Accounts)
	}

	for _, t := range tasks {
		st.Tasks = append(st.Tasks, TaskStatus{Task: t, Unit: UnitName(t.Name) + ".service", Schedule: everyText(t.EveryMinutes)})
	}
	for _, u := range manual {
		cmds := make([][]string, len(u.commands))
		for i, c := range u.commands {
			cmds[i] = redact(c)
		}
		st.Tasks = append(st.Tasks, TaskStatus{Unit: u.unit, Manual: true, Commands: cmds})
	}
	if len(st.Tasks) > 0 {
		if err := m.fillRuns(ctx, st.Tasks); err != nil {
			return st, err
		}
	}
	return st, nil
}

func usedBy(name string, tasks []Task, manual []manualUnit) []string {
	used := []string{}
	for _, t := range tasks {
		if t.Account == name {
			used = append(used, t.Name)
		}
	}
	for _, u := range manual {
		if slices.ContainsFunc(u.commands, func(c []string) bool {
			return slices.ContainsFunc(c, func(w string) bool { return strings.HasPrefix(w, name+":") })
		}) {
			used = append(used, u.unit)
		}
	}
	return used
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// fillRuns adds what systemd and the journal know about the runs.
func (m *Manager) fillRuns(ctx context.Context, list []TaskStatus) error {
	var units []string
	for _, t := range list {
		base := strings.TrimSuffix(t.Unit, ".service")
		units = append(units, t.Unit, base+".timer")
	}
	out, err := systemctl(ctx, append([]string{"show", "--timestamp=unix", "--no-pager",
		"-p", "Id,LoadState,ActiveState,Result,InvocationID,InactiveExitTimestamp,StateChangeTimestamp,Description,TimersCalendar"}, units...)...)
	if err != nil {
		return err
	}
	show := map[string]map[string]string{}
	for _, b := range parseShow(out) {
		show[b["Id"]] = b
	}
	for i := range list {
		t := &list[i]
		s := show[t.Unit]
		if s == nil {
			continue
		}
		if t.Manual {
			t.Description = s["Description"]
		}
		timer := show[strings.TrimSuffix(t.Unit, ".service")+".timer"]
		if timer != nil && timer["LoadState"] == "loaded" {
			t.Scheduled = timer["ActiveState"] == "active"
			if t.Scheduled {
				t.Next = nextElapse(timer["TimersCalendar"])
			}
			if t.Manual {
				t.Schedule = calendar(timer["TimersCalendar"])
			}
		}
		t.Running = s["ActiveState"] == "activating" || s["ActiveState"] == "deactivating"
		t.Started = unixTime(s["InactiveExitTimestamp"])
		if t.Started == 0 {
			continue
		}
		if !t.Running {
			t.Ended = unixTime(s["StateChangeTimestamp"])
			t.Result = "success"
			if s["Result"] != "success" {
				t.Result = "failed"
			}
		}
		id := s["InvocationID"]
		if id == "" || hasControl(id) || strings.ContainsAny(id, " =") {
			continue
		}
		log, err := command(ctx, nil, "journalctl", "_SYSTEMD_INVOCATION_ID="+id, "-o", "cat", "--no-pager", "-q", "-n", "5000")
		if err != nil {
			continue
		}
		steps := 1
		if t.Manual {
			steps = len(t.Commands)
		} else if t.Direction == Both {
			steps = 2
		}
		cur, total, lastErr := parseRun(strings.Split(log, "\n"), steps)
		if t.Running {
			t.Progress = cur
		} else {
			t.Last = total
		}
		if lastErr != "" && (t.Running || t.Result == "failed" || (total != nil && total.Errors > 0)) {
			t.Error = lastErr
		}
	}
	return nil
}

// parseShow reads systemctl show for several units: blocks of Key=value
// lines with blank lines between them.
func parseShow(out string) []map[string]string {
	var blocks []map[string]string
	cur := map[string]string{}
	for l := range strings.SplitSeq(out, "\n") {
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

// unixTime reads a time systemctl show printed with --timestamp=unix.
func unixTime(v string) int64 {
	n, err := strconv.ParseInt(strings.TrimPrefix(v, "@"), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// calendar takes the OnCalendar= expressions out of TimersCalendar.
func calendar(v string) string {
	var specs []string
	for part := range strings.SplitSeq(v, "{") {
		if s, ok := strings.CutPrefix(strings.TrimSpace(part), "OnCalendar="); ok {
			s, _, _ = strings.Cut(s, " ;")
			specs = append(specs, strings.TrimSpace(s))
		}
	}
	return strings.Join(specs, ", ")
}

// nextElapse is the soonest next_elapse=@<unix> in TimersCalendar:
// systemctl prints NextElapseUSecRealtime as a date, whatever --timestamp
// says.
func nextElapse(v string) int64 {
	var next int64
	for part := range strings.SplitSeq(v, "next_elapse=") {
		f, _, _ := strings.Cut(part, " ")
		if n := unixTime(f); n > 0 && strings.HasPrefix(f, "@") && (next == 0 || n < next) {
			next = n
		}
	}
	return next
}

// stats is the part of an rclone stats line byonas uses.
type stats struct {
	Bytes          int64    `json:"bytes"`
	Checks         int64    `json:"checks"`
	Deletes        int64    `json:"deletes"`
	ElapsedTime    float64  `json:"elapsedTime"`
	Errors         int64    `json:"errors"`
	ETA            *float64 `json:"eta"`
	LastError      string   `json:"lastError"`
	Speed          float64  `json:"speed"`
	TotalBytes     int64    `json:"totalBytes"`
	TotalChecks    int64    `json:"totalChecks"`
	TotalTransfers int64    `json:"totalTransfers"`
	Transfers      int64    `json:"transfers"`
	Transferring   []struct {
		Name string `json:"name"`
	} `json:"transferring"`
}

// parseRun reads the journal of one run: the progress of its last stats
// line, the totals over its steps, and the last error. A step starts where
// the elapsed time drops: a new rclone process.
func parseRun(lines []string, steps int) (cur, total *Progress, lastErr string) {
	var finals []stats
	var last *stats
	var summary string
	step := -1
	defer func() {
		if lastErr == "" {
			lastErr = summary
		}
	}()
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "{") {
			continue
		}
		var e struct {
			Level  string `json:"level"`
			Msg    string `json:"msg"`
			Object string `json:"object"`
			Stats  *stats `json:"stats"`
		}
		if json.Unmarshal([]byte(l), &e) != nil {
			continue
		}
		if e.Level == "error" || e.Level == "critical" || e.Level == "fatal" {
			msg := strings.TrimSpace(e.Msg)
			switch {
			case strings.HasPrefix(msg, "Attempt ") || strings.HasPrefix(msg, "not deleting "):
				// What follows from an error, not the error.
				summary = msg
			case e.Object != "":
				lastErr = e.Object + ": " + msg
			default:
				lastErr = msg
			}
		}
		if e.Stats == nil {
			continue
		}
		if last == nil || e.Stats.ElapsedTime < last.ElapsedTime {
			step++
			finals = append(finals, *e.Stats)
		}
		finals[len(finals)-1] = *e.Stats
		last = e.Stats
		if last.LastError != "" && lastErr == "" {
			lastErr = last.LastError
		}
	}
	if last == nil {
		return nil, nil, lastErr
	}
	if steps < step+1 {
		steps = step + 1
	}
	cur = progress(*last, step, steps)
	total = &Progress{Step: step, Steps: steps}
	for _, f := range finals {
		total.Bytes += f.Bytes
		total.TotalBytes += f.TotalBytes
		total.Transfers += f.Transfers
		total.TotalTransfers += f.TotalTransfers
		total.Checks += f.Checks
		total.TotalChecks += f.TotalChecks
		total.Deletes += f.Deletes
		total.Errors += f.Errors
		total.Elapsed += f.ElapsedTime
	}
	return cur, total, lastErr
}

func progress(s stats, step, steps int) *Progress {
	p := &Progress{
		Step: step, Steps: steps, Bytes: s.Bytes, TotalBytes: s.TotalBytes, Transfers: s.Transfers,
		TotalTransfers: s.TotalTransfers, Checks: s.Checks, TotalChecks: s.TotalChecks, Deletes: s.Deletes,
		Errors: s.Errors, Speed: s.Speed, ETA: s.ETA, Elapsed: s.ElapsedTime,
	}
	for _, f := range s.Transferring {
		p.Current = append(p.Current, f.Name)
	}
	return p
}

// fillUsage adds rclone about to the accounts: from a cache of 10
// minutes, refreshed in the background. It never waits for rclone, which
// takes seconds per account: the page shows at once, and asks again while
// pending says a refresh runs.
func (m *Manager) fillUsage(list []Account) (pending bool) {
	m.aboutMu.Lock()
	var stale []string
	now := time.Now()
	for _, a := range list {
		e, ok := m.about[a.Name]
		ttl := 10 * time.Minute
		if e.err != "" {
			ttl = time.Minute
		}
		if !ok || now.Sub(e.at) > ttl {
			stale = append(stale, a.Name)
		}
	}
	done := m.refreshing
	if len(stale) > 0 && done == nil {
		done = make(chan struct{})
		m.refreshing = done
		go m.refreshAbout(stale, done)
	}
	defer m.aboutMu.Unlock()
	for i := range list {
		if e, ok := m.about[list[i].Name]; ok {
			list[i].Usage, list[i].Error = e.usage, e.err
		}
	}
	return done != nil
}

// refreshAbout asks rclone about for each account, one after the other:
// rclone may write a renewed login back to rclone.conf.
func (m *Manager) refreshAbout(names []string, done chan struct{}) {
	for _, name := range names {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		u, err := m.aboutOne(ctx, name)
		cancel()
		e := aboutEntry{at: time.Now(), usage: u}
		if err != nil {
			e.err = err.Error()
		}
		m.aboutMu.Lock()
		m.about[name] = e
		m.aboutMu.Unlock()
	}
	m.aboutMu.Lock()
	m.refreshing = nil
	m.aboutMu.Unlock()
	close(done)
}

func (m *Manager) aboutOne(ctx context.Context, name string) (*Usage, error) {
	out, err := m.rclone(ctx, "about", name+":", "--json")
	if err != nil {
		return nil, err
	}
	var u Usage
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		return nil, fmt.Errorf("rclone about: %w", err)
	}
	return &u, nil
}

func (m *Manager) forgetAbout(name string) {
	m.aboutMu.Lock()
	delete(m.about, name)
	m.aboutMu.Unlock()
}

// AccountArgs adds an account.
type AccountArgs struct {
	Name     string `json:"name"`
	Provider string `json:"provider"`
	// Token is what rclone authorize printed.
	Token        string `json:"token"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// TokenArgs logs an account in again.
type TokenArgs struct {
	Name  string `json:"name"`
	Token string `json:"token"`
}

// NameArgs names an account or a task.
type NameArgs struct {
	Name string `json:"name"`
}

// SaveArgs creates or changes a task.
type SaveArgs struct {
	Task
	New bool `json:"new"`
}

// UnitArgs names the unit of a task.
type UnitArgs struct {
	Unit string `json:"unit"`
}

func (m *Manager) needRclone() error {
	if !exists(Rclone) {
		return rpc.BadRequest("rclone is not installed")
	}
	return nil
}

// AddAccount writes a new remote to rclone.conf with the token of rclone
// authorize, and checks that it works.
func (m *Manager) AddAccount(ctx context.Context, a AccountArgs) error {
	if err := m.needRclone(); err != nil {
		return err
	}
	if !accountName.MatchString(a.Name) {
		return rpc.BadRequest("an account name is letters, digits, dashes and underscores, up to 32 characters")
	}
	if _, ok := Providers[a.Provider]; !ok {
		return rpc.BadRequest("byonas sets up Google Drive, Dropbox and OneDrive")
	}
	if hasControl(a.ClientID) || hasControl(a.ClientSecret) || (a.ClientID == "") != (a.ClientSecret == "") {
		return rpc.BadRequest("an OAuth app of your own needs both its client ID and its secret")
	}
	tok, err := token(a.Token)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if slices.ContainsFunc(m.accounts(), func(x account) bool { return x.name == a.Name }) {
		return rpc.BadRequest("there is already an account %s", a.Name)
	}
	if err := os.MkdirAll(filepath.Dir(ConfigFile), 0o700); err != nil {
		return err
	}
	args := []string{"config", "create", a.Name, a.Provider}
	if a.ClientID != "" {
		args = append(args, "client_id", a.ClientID, "client_secret", a.ClientSecret)
	}
	if err := m.configure(ctx, a.Name, args, tok); err != nil {
		m.rclone(context.WithoutCancel(ctx), "config", "delete", a.Name)
		return err
	}
	m.forgetAbout(a.Name)
	if _, err := m.aboutOne(ctx, a.Name); err != nil {
		m.rclone(context.WithoutCancel(ctx), "config", "delete", a.Name)
		return rpc.BadRequest("%s does not accept this login: %v", Providers[a.Provider], err)
	}
	m.Log.Info("cloud sync account added", "name", a.Name, "provider", a.Provider)
	return nil
}

// SetToken logs an account in again, with a new token of rclone authorize.
func (m *Manager) SetToken(ctx context.Context, a TokenArgs) error {
	if err := m.needRclone(); err != nil {
		return err
	}
	tok, err := token(a.Token)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.ContainsFunc(m.accounts(), func(x account) bool { return x.name == a.Name }) {
		return rpc.BadRequest("there is no account %s", a.Name)
	}
	if err := m.configure(ctx, a.Name, []string{"config", "update", a.Name, "token", tok, "config_refresh_token", "false"}, tok); err != nil {
		return err
	}
	m.forgetAbout(a.Name)
	if _, err := m.aboutOne(ctx, a.Name); err != nil {
		return rpc.BadRequest("the account does not accept this login: %v", err)
	}
	m.Log.Info("cloud sync account logged in again", "name", a.Name)
	return nil
}

// configure runs rclone config with --non-interactive and answers its
// questions: no browser on this machine, the token from rclone authorize,
// and the default for everything else.
func (m *Manager) configure(ctx context.Context, name string, args []string, tok string) error {
	for range 20 {
		out, err := m.rclone(ctx, append(args, "--non-interactive")...)
		if err != nil {
			return err
		}
		var q struct {
			State  string `json:"State"`
			Option *struct {
				Name     string `json:"Name"`
				Default  any    `json:"Default"`
				Required bool   `json:"Required"`
			} `json:"Option"`
			Error string `json:"Error"`
		}
		i := strings.Index(out, "{")
		if i < 0 {
			return nil
		}
		if err := json.Unmarshal([]byte(out[i:]), &q); err != nil {
			return fmt.Errorf("rclone config: %w", err)
		}
		if q.Error != "" {
			return rpc.BadRequest("rclone: %s", q.Error)
		}
		if q.State == "" || q.Option == nil {
			return nil
		}
		answer, err := answerFor(q.Option.Name, q.Option.Default, q.Option.Required, tok)
		if err != nil {
			return err
		}
		args = []string{"config", "update", name, "--continue", "--state", q.State, "--result", answer}
	}
	return errors.New("rclone config kept asking questions")
}

func answerFor(option string, def any, required bool, tok string) (string, error) {
	switch option {
	case "config_is_local":
		return "false", nil
	case "config_token":
		return tok, nil
	}
	switch v := def.(type) {
	case bool:
		return strconv.FormatBool(v), nil
	case string:
		if v == "" && required {
			break
		}
		return v, nil
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64), nil
	case nil:
		if !required {
			return "", nil
		}
	}
	return "", rpc.BadRequest("rclone asks for %s, which byonas cannot answer for you: set this account up with rclone config", option)
}

// RemoveAccount removes a remote that no task uses.
func (m *Manager) RemoveAccount(ctx context.Context, a NameArgs) error {
	if err := m.needRclone(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.ContainsFunc(m.accounts(), func(x account) bool { return x.name == a.Name }) {
		return rpc.BadRequest("there is no account %s", a.Name)
	}
	tasks, err := m.tasks()
	if err != nil {
		return err
	}
	if used := usedBy(a.Name, tasks, m.manualUnits()); len(used) > 0 {
		return rpc.BadRequest("%s is used by %s: remove that first", a.Name, strings.Join(used, ", "))
	}
	if _, err := m.rclone(ctx, "config", "delete", a.Name); err != nil {
		return err
	}
	m.forgetAbout(a.Name)
	m.Log.Info("cloud sync account removed", "name", a.Name)
	return nil
}

// SaveTask creates or changes a task: its units, its timer, and the list.
// A new task runs at once.
func (m *Manager) SaveTask(ctx context.Context, a SaveArgs) error {
	if err := m.needRclone(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tasks, err := m.tasks()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(tasks, func(t Task) bool { return t.Name == a.Name })
	if a.New && i >= 0 {
		return rpc.BadRequest("there is already a task %s", a.Name)
	}
	if !a.New && i < 0 {
		return rpc.BadRequest("there is no task %s", a.Name)
	}
	t := a.Task
	accounts := m.accounts()
	if err := t.check(accounts, tasks); err != nil {
		return err
	}
	info, err := os.Stat(t.Local)
	switch {
	case err == nil && !info.IsDir():
		return rpc.BadRequest("%s is a file, not a folder", t.Local)
	case errors.Is(err, fs.ErrNotExist) && t.Direction != Down:
		return rpc.BadRequest("%s does not exist", t.Local)
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	kind := accounts[slices.IndexFunc(accounts, func(x account) bool { return x.name == t.Account })].kind
	service, timer := t.unitFiles(kind)
	unit := UnitName(t.Name)
	if err := writeFile(filepath.Join(UnitDir, unit+".service"), []byte(service), 0o644); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(UnitDir, unit+".timer"), []byte(timer), 0o644); err != nil {
		return err
	}
	if i >= 0 {
		tasks[i] = t
	} else {
		tasks = append(tasks, t)
	}
	if err := m.saveTasks(tasks); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := systemctl(ctx, "enable", "--now", unit+".timer"); err != nil {
		return err
	}
	if a.New {
		if _, err := systemctl(ctx, "start", "--no-block", unit+".service"); err != nil {
			return err
		}
	}
	m.Log.Info("cloud sync task saved", "name", t.Name, "local", t.Local, "remote", t.remote(), "direction", t.Direction)
	return nil
}

// RemoveTask stops a task and removes its units. The files stay, on the
// NAS and in the cloud.
func (m *Manager) RemoveTask(ctx context.Context, a NameArgs) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tasks, err := m.tasks()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(tasks, func(t Task) bool { return t.Name == a.Name })
	if i < 0 {
		return rpc.BadRequest("there is no task %s", a.Name)
	}
	unit := UnitName(a.Name)
	systemctl(ctx, "disable", "--now", unit+".timer")
	systemctl(ctx, "stop", unit+".service")
	for _, f := range []string{unit + ".service", unit + ".timer"} {
		if err := os.Remove(filepath.Join(UnitDir, f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := m.saveTasks(slices.Delete(tasks, i, i+1)); err != nil {
		return err
	}
	systemctl(ctx, "daemon-reload")
	systemctl(ctx, "reset-failed", unit+".service")
	m.Log.Info("cloud sync task removed", "name", a.Name)
	return nil
}

// Run starts a task now: one of byonas's, or a unit set up by hand that
// runs rclone.
func (m *Manager) Run(ctx context.Context, a UnitArgs) error {
	tasks, err := m.tasks()
	if err != nil {
		return err
	}
	ok := slices.ContainsFunc(tasks, func(t Task) bool { return UnitName(t.Name)+".service" == a.Unit }) ||
		slices.ContainsFunc(m.manualUnits(), func(u manualUnit) bool { return u.unit == a.Unit })
	if !ok {
		return rpc.BadRequest("%q is not a cloud sync task", a.Unit)
	}
	state, _ := systemctl(ctx, "show", "-p", "ActiveState", "--value", a.Unit)
	if s := strings.TrimSpace(state); s == "activating" || s == "deactivating" {
		return rpc.BadRequest("it is running already")
	}
	_, err = systemctl(ctx, "start", "--no-block", a.Unit)
	return err
}

func writeFile(file string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), "."+filepath.Base(file)+".*")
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

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// HandleStatus is cloudsync.status.
func (m *Manager) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[struct {
		Usage bool `json:"usage"`
	}](raw)
	if err != nil {
		return nil, err
	}
	return m.Status(ctx, a.Usage)
}

// HandleAddAccount is cloudsync.account.add.
func (m *Manager) HandleAddAccount(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[AccountArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.AddAccount(ctx, a)
}

// HandleToken is cloudsync.account.token.
func (m *Manager) HandleToken(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[TokenArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.SetToken(ctx, a)
}

// HandleRemoveAccount is cloudsync.account.remove.
func (m *Manager) HandleRemoveAccount(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.RemoveAccount(ctx, a)
}

// HandleSaveTask is cloudsync.task.save.
func (m *Manager) HandleSaveTask(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[SaveArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.SaveTask(ctx, a)
}

// HandleRemoveTask is cloudsync.task.remove.
func (m *Manager) HandleRemoveTask(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[NameArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.RemoveTask(ctx, a)
}

// HandleRun is cloudsync.run.
func (m *Manager) HandleRun(ctx context.Context, raw json.RawMessage) (any, error) {
	a, err := decode[UnitArgs](raw)
	if err != nil {
		return nil, err
	}
	return struct{}{}, m.Run(ctx, a)
}

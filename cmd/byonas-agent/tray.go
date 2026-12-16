//go:build linux || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"fyne.io/systray"

	"github.com/gsid-nl/byonas/internal/agent"
)

// The tray icon runs in the session of the person at the machine, started
// at login. It reads the status.json the service writes, every
// trayEvery: its colour is the worst of what the status says. A click
// opens its menu, which says it line by line, with what the machine knows
// of its own agent, such as its version; only "Open the Backups page"
// goes to byonas. It gives a notification when something goes
// wrong or waits for the person. When the service runs a newer version
// than the tray, the tray starts the new one in its place.

const (
	trayEvery = 2 * time.Second
	// trayLines is how many lines of the status the menu shows.
	trayLines = 16
	// trayAbout is how many lines Status.About has at most.
	trayAbout = 3
	// traySwitch is the VPN's switch in the menu.
	traySwitch = "VPN when away from home"
	// trayRestarted is set for a tray that a tray started for the version
	// in it, so it does not start itself again when its version is not
	// that one after all.
	trayRestarted = "BYONAS_TRAY_FOR"
	// Before a notification: how long the service must be gone, and a
	// sync must fail.
	downFor    = 5 * time.Minute
	syncFailed = 10 * time.Minute
)

func tray(ctx context.Context, dirs agent.Dirs) error {
	if err := trayLock(); err != nil {
		return err
	}
	t := &trayApp{dirs: dirs, look: make(chan struct{}, 1), sent: map[string]time.Time{}, conflicts: map[string]int{}, failing: map[string]time.Time{}}
	go func() {
		<-ctx.Done()
		systray.Quit()
	}()
	systray.Run(t.ready, func() {})
	return nil
}

type trayApp struct {
	dirs agent.Dirs

	mu     sync.Mutex
	url    string
	lines  []agent.Line
	level  agent.Level
	shown  []string
	header *systray.MenuItem
	items  []*systray.MenuItem
	about  []*systray.MenuItem
	// vpn is the VPN's switch, vpnOff what it says now; look makes the
	// tray read the status at once.
	vpn    *systray.MenuItem
	vpnOff bool
	look   chan struct{}

	// For the notifications: when each was sent, by key; what was seen
	// at the poll before.
	first     bool
	sent      map[string]time.Time
	lastEnd   time.Time
	restore   string
	conflicts map[string]int
	failing   map[string]time.Time
	down      time.Time
}

func (t *trayApp) ready() {
	t.level = -1
	t.first = true
	systray.SetTitle("byonas")
	t.header = systray.AddMenuItem("byonas", "")
	t.header.Disable()
	systray.AddSeparator()
	for i := range trayLines {
		it := systray.AddMenuItem("", "")
		it.Hide()
		t.items = append(t.items, it)
		go t.clicks(it, i)
	}
	systray.AddSeparator()
	for range trayAbout {
		it := systray.AddMenuItem("", "")
		it.Disable()
		it.Hide()
		t.about = append(t.about, it)
	}
	systray.AddSeparator()
	t.vpn = systray.AddMenuItemCheckbox(traySwitch, "Connect this machine to home by itself when it is outside", false)
	t.vpn.Hide()
	go t.switches()
	open := systray.AddMenuItem("Open the Backups page", "")
	go func() {
		for range open.ClickedCh {
			t.openBackups()
		}
	}()
	quit := systray.AddMenuItem("Quit", "Hide this icon until the next login")
	go func() {
		<-quit.ClickedCh
		systray.Quit()
	}()
	// Without SetOnTapped, a click on the icon opens the menu.
	go func() {
		for {
			t.poll()
			select {
			case <-time.After(trayEvery):
			case <-t.look:
			}
		}
	}()
}

// clicks: a line about a folder opens it; the other lines only say
// something.
func (t *trayApp) clicks(it *systray.MenuItem, line int) {
	for range it.ClickedCh {
		t.mu.Lock()
		folder := ""
		if line < len(t.lines) {
			folder = t.lines[line].Folder
		}
		t.mu.Unlock()
		if folder != "" {
			openPath(folder)
		}
	}
}

// switches turns the VPN's switch over at each click.
func (t *trayApp) switches() {
	for range t.vpn.ClickedCh {
		t.mu.Lock()
		to := "off"
		if t.vpnOff {
			to = "auto"
		}
		t.mu.Unlock()
		if err := agent.Ask(context.Background(), t.dirs, agent.Control{VPN: to}); err != nil {
			notify("The VPN was not switched", err.Error(), agent.LevelError)
			continue
		}
		// The service writes its status right after its answer.
		time.Sleep(300 * time.Millisecond)
		select {
		case t.look <- struct{}{}:
		default:
		}
	}
}

func (t *trayApp) openBackups() {
	t.mu.Lock()
	url := t.url
	t.mu.Unlock()
	if url != "" {
		openPath(strings.TrimSuffix(url, "/") + "/#backups")
	}
}

func (t *trayApp) poll() {
	s, err := agent.ReadStatus(t.dirs)
	now := time.Now()
	switch {
	case errors.Is(err, agent.ErrNoStatus):
		if !trayInstalled() {
			// The agent is uninstalled.
			systray.Quit()
			return
		}
		s = nil
	case err != nil:
		// The service is replacing the file right now.
		return
	case !s.Stale && s.Version != agent.Version && os.Getenv(trayRestarted) != s.Version:
		if err := restartTray(s.Version); err == nil {
			systray.Quit()
			return
		}
	}
	t.show(s, now)
	t.notifyAbout(s, now)
}

func (t *trayApp) show(s *agent.Status, now time.Time) {
	var level agent.Level
	var head string
	var lines, about []agent.Line
	if s == nil {
		level, head = agent.LevelError, "The byonas agent does not run"
		lines = []agent.Line{{Text: "Start it: " + startHint, Level: agent.LevelError}}
		about = []agent.Line{{Text: "Agent version " + agent.Version}}
	} else {
		level, head = s.Headline(now)
		lines, about = s.Lines(now), s.About(now)
	}
	if len(lines) > trayLines {
		lines = append(lines[:trayLines-1], agent.Line{Text: "More on the Backups page"})
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if s != nil {
		t.url = s.URL
	}
	t.lines = lines
	if level != t.level {
		t.level = level
		systray.SetIcon(trayIcon(level))
	}
	tip := "byonas: " + head
	if s != nil {
		tip = "byonas on " + s.Name + ": " + head
	}
	if len(tip) > 120 {
		tip = tip[:117] + "..."
	}
	vpn := ""
	if s != nil && s.VPN != nil && !s.Stale && !s.Unknown {
		vpn = "on"
		if t.vpnOff = s.VPN.Off; t.vpnOff {
			vpn = "off"
		}
	}
	shown := slices.Concat([]string{tip, vpn}, texts(lines), []string{""}, texts(about))
	if slices.Equal(shown, t.shown) {
		return
	}
	t.shown = shown
	systray.SetTooltip(tip)
	t.header.SetTitle(tip)
	switch vpn {
	case "on":
		t.vpn.Check()
		t.vpn.Show()
	case "off":
		t.vpn.Uncheck()
		t.vpn.Show()
	default:
		t.vpn.Hide()
	}
	for i, it := range t.items {
		if i < len(lines) {
			it.SetTitle(lines[i].Text)
			if lines[i].Folder != "" {
				it.Enable()
			} else {
				it.Disable()
			}
			it.Show()
		} else {
			it.Hide()
		}
	}
	for i, it := range t.about {
		if i < len(about) {
			it.SetTitle(about[i].Text)
			it.Show()
		} else {
			it.Hide()
		}
	}
}

// notifyAbout gives the notifications for what changed since the poll
// before: a failed backup, a finished restore, deletes that wait, new
// conflicts, a sync that keeps failing, the service gone.
func (t *trayApp) notifyAbout(s *agent.Status, now time.Time) {
	first := t.first
	t.first = false
	if s == nil || s.Stale {
		if t.down.IsZero() {
			t.down = now
		}
		if now.Sub(t.down) >= downFor {
			t.send("down", 24*time.Hour, agent.LevelError, "The byonas agent does not run",
				"Your backups and folder syncs wait until it runs again. Start it: "+startHint)
		}
		return
	}
	t.down = time.Time{}
	if s.Unknown {
		t.send("unknown", 24*time.Hour, agent.LevelError, "byonas does not know this machine any more",
			"Pair it again with the code from the Backups page.")
	}
	if l := s.Last; l != nil && !l.End.Equal(t.lastEnd) {
		t.lastEnd = l.End
		if !l.OK && !l.Stopped {
			t.send("failed:"+l.Error, 6*time.Hour, agent.LevelError, "The backup failed", l.Error)
		}
	}
	if s.Running == nil && s.LastGood != nil && now.Sub(*s.LastGood) > agent.StaleBackup(s.EveryHours) {
		t.send("stale", 24*time.Hour, agent.LevelWarn, "No good backup since "+agent.When(*s.LastGood, now),
			"This machine backs up every "+fmt.Sprint(s.EveryHours)+" hours, when it can reach byonas.")
	}
	if r := s.Restore; r != nil && r.End != nil {
		key := r.ID + r.End.String()
		if !first && key != t.restore {
			if r.OK {
				t.send("restore:"+key, 0, agent.LevelOK, "The restore is done", "The files are in "+r.Target+".")
			} else {
				t.send("restore:"+key, 0, agent.LevelError, "The restore failed", r.Error)
			}
		}
		t.restore = key
	}
	for _, f := range s.Syncs {
		if f.Deletes > 0 && f.Stopped != nil {
			t.send("deletes:"+f.ID+f.Stopped.String(), 0, agent.LevelWarn, f.Local+": deletes wait for you",
				fmt.Sprintf("The sync did not delete %d files and folders. Allow it, or not, on the Backups page.", f.Deletes))
		}
		if seen, ok := t.conflicts[f.ID]; ok && f.Conflicts > seen {
			t.send("", 0, agent.LevelWarn, f.Local+": both sides changed a file",
				"Both versions are kept: the one from this machine has \"(conflict\" in its name.")
		}
		t.conflicts[f.ID] = f.Conflicts
		if f.Error == "" {
			delete(t.failing, f.ID)
			continue
		}
		if _, ok := t.failing[f.ID]; !ok {
			t.failing[f.ID] = now
		}
		if now.Sub(t.failing[f.ID]) >= syncFailed {
			t.send("sync:"+f.ID+f.Error, 24*time.Hour, agent.LevelError, f.Local+": the sync fails", f.Error)
		}
	}
}

// send gives a notification, unless the one with key was given within
// every (0: only once). An empty key always sends.
func (t *trayApp) send(key string, every time.Duration, level agent.Level, title, body string) {
	if key != "" {
		if at, ok := t.sent[key]; ok && (every == 0 || time.Since(at) < every) {
			return
		}
		t.sent[key] = time.Now()
	}
	notify(title, body, level)
}

func texts(lines []agent.Line) []string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = l.Text
	}
	return out
}

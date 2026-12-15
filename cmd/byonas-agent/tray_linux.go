package main

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/godbus/dbus/v5"

	"github.com/gsid-nl/byonas/internal/agent"
)

// On Linux the tray icon is a StatusNotifierItem (KDE, and GNOME with the
// AppIndicator extension, as Ubuntu has it), started at login from
// /etc/xdg/autostart; notifications go to the desktop over D-Bus.

const autostartFile = "/etc/xdg/autostart/byonas-agent-tray.desktop"

const autostart = `[Desktop Entry]
Type=Application
Name=byonas agent
Comment=How the backups and folder syncs of this machine go
Exec=/usr/local/bin/byonas-agent tray
Icon=drive-harddisk
Terminal=false
NoDisplay=true
X-GNOME-Autostart-enabled=true
`

var trayIcon = func(level agent.Level) []byte { return iconPNG(level, 64) }

// ensureTray makes the tray icon start at login, on a machine with a
// desktop. The service does it at every start, for the agents that
// updated themselves to a version with a tray.
func ensureTray(log *slog.Logger) {
	if os.Geteuid() != 0 {
		return
	}
	if fi, err := os.Stat(filepath.Dir(autostartFile)); err != nil || !fi.IsDir() {
		return
	}
	if b, err := os.ReadFile(autostartFile); err == nil && bytes.Equal(b, []byte(autostart)) {
		return
	}
	if err := os.WriteFile(autostartFile, []byte(autostart), 0o644); err != nil {
		log.Warn("cannot start the tray icon at login", "err", err)
	}
}

func removeTray() { os.Remove(autostartFile) }

func trayInstalled() bool { return fileExists(autostartFile) }

var trayLockFile *os.File

// trayLock: one tray per session.
func trayLock() error {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	name := "byonas-agent-tray.lock"
	if dir == "" {
		dir, name = os.TempDir(), fmt.Sprintf("byonas-agent-tray-%d.lock", os.Getuid())
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return errors.New("the tray icon runs already")
	}
	trayLockFile = f
	return nil
}

// restartTray starts the installed byonas-agent in this process: the lock
// goes with the old program (it is closed on exec).
func restartTray(version string) error {
	exe := "/usr/local/bin/byonas-agent"
	if !fileExists(exe) {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	return syscall.Exec(exe, []string{exe, "tray"}, append(os.Environ(), trayRestarted+"="+version))
}

func openPath(p string) {
	cmd := exec.Command("xdg-open", p)
	if cmd.Start() == nil {
		go cmd.Wait()
	}
}

func notify(title, body string, level agent.Level) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return
	}
	urgency := byte(1)
	if level == agent.LevelError {
		urgency = 2
	}
	conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications").Call(
		"org.freedesktop.Notifications.Notify", 0, "byonas", uint32(0), "drive-harddisk", title, body,
		[]string{}, map[string]dbus.Variant{"urgency": dbus.MakeVariant(urgency)}, int32(-1))
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

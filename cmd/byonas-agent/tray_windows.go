package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/gsid-nl/byonas/internal/agent"
)

// On Windows the tray icon is byonas-agent-tray.exe, which starts at
// login (the Run key of the machine). It is byonas-agent.exe with one
// field changed: the subsystem in its header says it is a windowed
// program, so Windows opens no console window for it. The service makes
// that copy at every start, so it is always the service's own version,
// and self-update stays one file.

const (
	runKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Run`
	runValue = "byonas-agent"
	trayName = "byonas-agent-tray.exe"
)

var trayIcon = icoFile(16, 20, 24, 32, 48)

func trayExe() string { return filepath.Join(installDir(), trayName) }

// ensureTray writes the tray program from the installed agent and makes
// it start at login, as the service or install. Old programs a tray held
// while they were replaced go, when they can.
func ensureTray(log *slog.Logger) {
	exe := filepath.Join(installDir(), "byonas-agent.exe")
	if !windows.GetCurrentProcessToken().IsElevated() || !fileExists(exe) {
		return
	}
	olds, _ := filepath.Glob(filepath.Join(installDir(), "*.old"))
	for _, p := range olds {
		os.Remove(p)
	}
	if err := writeTray(exe); err != nil {
		log.Warn("cannot write the tray program", "err", err)
		return
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, runKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		log.Warn("cannot start the tray icon at login", "err", err)
		return
	}
	defer k.Close()
	want := `"` + trayExe() + `"`
	if v, _, err := k.GetStringValue(runValue); err != nil || v != want {
		if err := k.SetStringValue(runValue, want); err != nil {
			log.Warn("cannot start the tray icon at login", "err", err)
		}
	}
}

// writeTray writes the copy of exe for the tray, unless it is there. A
// tray that runs keeps its program: that is renamed to .old first.
func writeTray(exe string) error {
	b, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if err := windowed(b); err != nil {
		return err
	}
	dst := trayExe()
	if have, err := os.ReadFile(dst); err == nil && bytes.Equal(have, b) {
		return nil
	}
	if fileExists(dst) && os.Remove(dst) != nil {
		old := dst + ".old"
		if fileExists(old) && os.Remove(old) != nil {
			old = fmt.Sprintf("%s.%d.old", dst, time.Now().Unix())
		}
		if err := os.Rename(dst, old); err != nil {
			return err
		}
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// windowed sets the subsystem in the PE header of b to a windowed program
// (IMAGE_SUBSYSTEM_WINDOWS_GUI), as go build -ldflags -H=windowsgui does.
func windowed(b []byte) error {
	if len(b) < 0x40 {
		return errors.New("not a Windows program")
	}
	pe := int(binary.LittleEndian.Uint32(b[0x3c:]))
	// The PE signature, the COFF header (20 bytes), then the optional
	// header, with the subsystem at 68 in both PE32 and PE32+.
	sub := pe + 4 + 20 + 68
	if pe < 0 || sub+2 > len(b) || string(b[pe:pe+4]) != "PE\x00\x00" {
		return errors.New("not a Windows program")
	}
	binary.LittleEndian.PutUint16(b[sub:], 2)
	return nil
}

func removeTray() {
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, runKey, registry.SET_VALUE); err == nil {
		k.DeleteValue(runValue)
		k.Close()
	}
}

func trayInstalled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

// startTray starts the tray for the person at the desktop after install:
// through Explorer, so it does not run as Administrator.
func startTray() {
	exec.Command("explorer.exe", trayExe()).Start()
}

var trayMutex windows.Handle

// trayLock: one tray per session.
func trayLock() error {
	name, _ := windows.UTF16PtrFromString(`Local\byonas-agent-tray`)
	h, err := windows.CreateMutex(nil, false, name)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(h)
		return errors.New("the tray icon runs already")
	}
	if err != nil {
		return err
	}
	trayMutex = h
	return nil
}

var oldSuffix = regexp.MustCompile(`(\.\d+)?\.old$`)

// restartTray starts the tray program the service just wrote; the caller
// then ends.
func restartTray(version string) error {
	exe := trayExe()
	if !fileExists(exe) {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		exe = oldSuffix.ReplaceAllString(self, "")
	}
	windows.CloseHandle(trayMutex)
	cmd := exec.Command(exe, "tray")
	cmd.Env = append(os.Environ(), trayRestarted+"="+version)
	if err := cmd.Start(); err != nil {
		trayLock()
		return err
	}
	return nil
}

func openPath(p string) {
	exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", p).Start()
}

// A notification is a balloon of the tray icon, which Windows 10 and 11
// show as a toast. fyne.io/systray does not do balloons, so this finds
// its window (class SystrayClass, in this process) and changes its icon
// (ID 100) itself.

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	shell32                   = windows.NewLazySystemDLL("shell32.dll")
	pFindWindowEx             = user32.NewProc("FindWindowExW")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pShellNotifyIcon          = shell32.NewProc("Shell_NotifyIconW")
)

type notifyIconData struct {
	Size                       uint32
	Wnd                        windows.Handle
	ID, Flags, CallbackMessage uint32
	Icon                       windows.Handle
	Tip                        [128]uint16
	State, StateMask           uint32
	Info                       [256]uint16
	Timeout, Version           uint32
	InfoTitle                  [64]uint16
	InfoFlags                  uint32
	GuidItem                   windows.GUID
	BalloonIcon                windows.Handle
}

func trayWindow() uintptr {
	class, _ := windows.UTF16PtrFromString("SystrayClass")
	var h uintptr
	for {
		h, _, _ = pFindWindowEx.Call(0, h, uintptr(unsafe.Pointer(class)), 0)
		if h == 0 {
			return 0
		}
		var pid uint32
		pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&pid)))
		if pid == uint32(os.Getpid()) {
			return h
		}
	}
}

func notify(title, body string, level agent.Level) {
	h := trayWindow()
	if h == 0 {
		return
	}
	const (
		nimModify   = 1
		nifInfo     = 0x10
		niifInfo    = 1
		niifWarning = 2
		niifError   = 3
	)
	nid := notifyIconData{Wnd: windows.Handle(h), ID: 100, Flags: nifInfo, InfoFlags: niifInfo}
	nid.Size = uint32(unsafe.Sizeof(nid))
	switch level {
	case agent.LevelWarn:
		nid.InfoFlags = niifWarning
	case agent.LevelError:
		nid.InfoFlags = niifError
	}
	copy(nid.InfoTitle[:len(nid.InfoTitle)-1], utf16.Encode([]rune(title)))
	copy(nid.Info[:len(nid.Info)-1], utf16.Encode([]rune(body)))
	pShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/gsid-nl/byonas/internal/agent"
)

// On Windows the agent is the service byonas-agent, as LocalSystem (to
// read every user's files, and for the shadow copies restic reads open
// files from), below normal priority. The program and its restic live in
// Program Files\byonas-agent; the config in ProgramData\byonas-agent, for
// SYSTEM and the Administrators only. The service manager starts it again
// when it ends with an error, which is also how a new version starts.

const serviceName = "byonas-agent"

func installDir() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "byonas-agent")
}

func install(ctx context.Context, dirs agent.Dirs, args []string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run this in PowerShell as Administrator, so the agent can read every user's files")
	}
	if err := pairForInstall(ctx, dirs, args); err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	exists := err == nil
	if exists {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
	}

	target := filepath.Join(installDir(), "byonas-agent.exe")
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Clean(self), target) {
		if err := os.MkdirAll(installDir(), 0o755); err != nil {
			return err
		}
		if err := copyFile(self, target); err != nil {
			return err
		}
	}
	fmt.Println("Getting restic ready…")
	if _, err := agent.Restic(ctx, installDir()); err != nil {
		return err
	}

	if exists {
		cfg, err := s.Config()
		if err != nil {
			return err
		}
		cfg.BinaryPathName = syscall.EscapeArg(target) + " run"
		cfg.StartType, cfg.DelayedAutoStart = mgr.StartAutomatic, true
		if err := s.UpdateConfig(cfg); err != nil {
			return err
		}
	} else {
		s, err = m.CreateService(serviceName, target, mgr.Config{
			DisplayName:      "byonas agent",
			Description:      "Backups of this machine to the NAS with byonas.",
			StartType:        mgr.StartAutomatic,
			DelayedAutoStart: true,
		}, "run")
		if err != nil {
			return err
		}
		defer s.Close()
	}
	actions := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
		{Type: mgr.ServiceRestart, Delay: time.Minute},
	}
	if err := s.SetRecoveryActions(actions, 24*3600); err != nil {
		return err
	}
	if err := s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	if err := s.Start(); err != nil {
		return err
	}
	ensureTray(slog.Default())
	startTray()
	fmt.Println("byonas-agent runs as a service now (Get-Service byonas-agent). The first backup starts within a minute.")
	fmt.Println("The tray icon (in the notification area) says how it goes, and starts at every login.")
	return nil
}

// stopAgent stops the service, if there is one.
func stopAgent(context.Context) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil
	}
	defer s.Close()
	return stopService(s)
}

// stopService stops the service and waits until it has.
func stopService(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil {
		return err
	}
	if st.State == svc.Stopped {
		return nil
	}
	if _, err := s.Control(svc.Stop); err != nil && st.State != svc.StopPending {
		return fmt.Errorf("stopping the service: %w", err)
	}
	for range 60 {
		time.Sleep(500 * time.Millisecond)
		if st, err = s.Query(); err == nil && st.State == svc.Stopped {
			return nil
		}
	}
	return errors.New("the service does not stop")
}

func uninstall(ctx context.Context) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return errors.New("there is no service byonas-agent")
	}
	defer s.Close()
	if err := stopService(s); err != nil {
		return err
	}
	if err := s.Delete(); err != nil {
		return err
	}
	// A tray that runs sees this and ends.
	removeTray()
	fmt.Printf("The service is removed. The program stays in %s and the config in %s; the backups stay on the NAS.\n", installDir(), agent.SystemDirs().Config)
	return nil
}

// runService runs the agent as the service, when the service manager
// started this program; false when it did not.
func runService(_ *slog.Logger, dirs agent.Dirs) (bool, error) {
	if ok, err := svc.IsWindowsService(); err != nil || !ok {
		return false, nil
	}
	log := slog.New(slog.NewTextHandler(openLog(dirs), nil))
	if err := windows.SetPriorityClass(windows.CurrentProcess(), windows.BELOW_NORMAL_PRIORITY_CLASS); err != nil {
		log.Warn("cannot lower the priority", "err", err)
	}
	return true, svc.Run(serviceName, &service{log: log, dirs: dirs})
}

// openLog is the agent's log file, agent.log in its config folder; a log
// over 5 MB moves to agent.log.1 first.
func openLog(dirs agent.Dirs) io.Writer {
	os.MkdirAll(dirs.Config, 0o700)
	p := filepath.Join(dirs.Config, "agent.log")
	if st, err := os.Stat(p); err == nil && st.Size() > 5<<20 {
		os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return io.Discard
	}
	return f
}

type service struct {
	log  *slog.Logger
	dirs agent.Dirs
}

func (s *service) Execute(_ []string, req <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runAgent(ctx, s.log, s.dirs) }()
	status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				status <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending}
				cancel()
				select {
				case <-done:
				case <-time.After(20 * time.Second):
				}
				return false, 0
			}
		case err := <-done:
			if errors.Is(err, agent.ErrRestart) {
				s.log.Info("ending, so the service manager starts the new version")
				return true, 1
			}
			if err != nil {
				s.log.Error("the agent stopped", "err", err)
				return true, 2
			}
			return false, 0
		}
	}
}

const startHint = "Start-Service byonas-agent, in PowerShell as Administrator"

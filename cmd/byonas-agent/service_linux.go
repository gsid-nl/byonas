//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/gsid-nl/byonas/internal/agent"
)

// unit is the systemd service: low CPU and disk priority, so a backup does
// not get in the way of working on the machine. It runs as root, to read
// every user's files.
const unit = `[Unit]
Description=byonas agent: backups of this machine to the NAS
Documentation=https://github.com/gsid-nl/byonas
Wants=network-online.target
After=network-online.target

[Service]
ExecStart=/usr/local/bin/byonas-agent run
Restart=on-failure
RestartSec=30
Nice=19
IOSchedulingClass=idle
CPUWeight=20
IOWeight=10

[Install]
WantedBy=multi-user.target
`

const unitFile = "/etc/systemd/system/byonas-agent.service"

func install(ctx context.Context, dirs agent.Dirs, args []string) error {
	if os.Geteuid() != 0 {
		return errors.New("install as root (sudo), so the agent can read every user's files")
	}
	if _, err := agent.FindRestic(); err != nil {
		return err
	}
	if err := pairForInstall(ctx, dirs, args); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self != "/usr/local/bin/byonas-agent" {
		if err := copyFile(self, "/usr/local/bin/byonas-agent"); err != nil {
			return err
		}
	}
	if err := os.WriteFile(unitFile, []byte(unit), 0o644); err != nil {
		return err
	}
	// restart, not start: when the agent is already running this is an
	// update, and the old binary has to go.
	for _, c := range [][]string{{"daemon-reload"}, {"enable", "byonas-agent.service"}, {"restart", "byonas-agent.service"}} {
		if out, err := exec.CommandContext(ctx, "systemctl", c...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %v: %s", c, out)
		}
	}
	fmt.Println("byonas-agent runs as a service now (byonas-agent status says how it goes). The first backup starts within a minute.")
	if fi, err := os.Stat(filepath.Dir(autostartFile)); err == nil && fi.IsDir() {
		fmt.Println("The tray icon starts at your next login; to see it now, run byonas-agent tray as yourself.")
	}
	return nil
}

// stopAgent stops the service, if there is one.
func stopAgent(ctx context.Context) error {
	if _, err := os.Stat(unitFile); err != nil {
		return nil
	}
	if out, err := exec.CommandContext(ctx, "systemctl", "stop", "byonas-agent.service").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl stop byonas-agent: %s", out)
	}
	return nil
}

func uninstall(ctx context.Context) error {
	exec.CommandContext(ctx, "systemctl", "disable", "--now", "byonas-agent.service").Run()
	if err := os.Remove(unitFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A tray that runs sees this and ends.
	removeTray()
	exec.CommandContext(ctx, "systemctl", "daemon-reload").Run()
	fmt.Println("The service is removed. The config stays in", agent.SystemDirs().Config, "and the backups stay on the NAS.")
	return nil
}

// runService: on Linux systemd runs the agent as a plain program.
func runService(*slog.Logger, agent.Dirs) (bool, error) { return false, nil }

const startHint = "sudo systemctl start byonas-agent"

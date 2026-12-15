// byonas-agent backs up the machine it runs on to a NAS with byonas. Pair
// and install it in one go with the command the Backups page shows:
//
//	sudo byonas-agent install -url https://nas -code ABCDE-FGHJK [-fingerprint ...]
//
// It then runs as a system service with low priority, so the machine stays
// usable while a backup runs.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/agent"
)

const usage = `byonas-agent backs up this machine to a NAS with byonas.

  byonas-agent install -url URL -code CODE [-fingerprint SHA256]
        pair with byonas and run as a system service (as root)
  byonas-agent pair -url URL -code CODE [-fingerprint SHA256]
        only pair: write the config, start nothing
  byonas-agent run       check in with byonas and back up when due (the service)
  byonas-agent backup    back up once now, in the foreground
  byonas-agent status    what this machine backs up and how the last backup went
  byonas-agent uninstall stop and remove the service; the backups on the NAS stay
  byonas-agent version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	dirs := agent.SystemDirs()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "install":
		err = install(ctx, dirs, os.Args[2:])
	case "pair":
		_, err = pair(ctx, dirs, os.Args[2:])
	case "run":
		err = run(ctx, log, dirs)
	case "backup":
		err = backupOnce(ctx, log, dirs)
	case "status":
		err = status(os.Stdout, dirs)
	case "uninstall":
		err = uninstall(ctx)
	case "version":
		fmt.Println(agent.Version)
	case "-h", "-help", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "byonas-agent:", err)
		os.Exit(1)
	}
}

func pair(ctx context.Context, dirs agent.Dirs, args []string) (*agent.Config, error) {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	url := fs.String("url", "", "byonas's address, such as https://nas.home")
	code := fs.String("code", "", "the code from the Backups page")
	fp := fs.String("fingerprint", "", "SHA-256 of the NAS's certificate, when it is self-signed")
	fs.Parse(args)
	if *url == "" || *code == "" {
		return nil, errors.New("give -url and -code, as the Backups page shows them")
	}
	if _, err := agent.Load(dirs); err == nil {
		return nil, fmt.Errorf("this machine is paired already (%s): byonas-agent uninstall, and delete that file, to pair it again", filepath.Join(dirs.Config, "agent.json"))
	}
	cfg, err := agent.Pair(ctx, *url, *code, *fp)
	if err != nil {
		return nil, err
	}
	if err := cfg.Save(dirs); err != nil {
		return nil, err
	}
	fmt.Printf("Paired as %s with %s. Backs up: %v.\n", cfg.Name, cfg.URL, cfg.Settings.Paths)
	return cfg, nil
}

func run(ctx context.Context, log *slog.Logger, dirs agent.Dirs) error {
	restic, err := agent.FindRestic()
	if err != nil {
		return err
	}
	a, err := agent.New(log, dirs, restic)
	if err != nil {
		return err
	}
	log.Info("byonas-agent started", "version", agent.Version, "restic", restic)
	err = a.Run(ctx)
	if errors.Is(err, agent.ErrRestart) {
		return restart()
	}
	return err
}

func backupOnce(ctx context.Context, log *slog.Logger, dirs agent.Dirs) error {
	restic, err := agent.FindRestic()
	if err != nil {
		return err
	}
	a, err := agent.New(log, dirs, restic)
	if err != nil {
		return err
	}
	if r := a.Backup(ctx); !r.OK {
		return errors.New(r.Error)
	}
	return nil
}

func status(w io.Writer, dirs agent.Dirs) error {
	cfg, err := agent.Load(dirs)
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "Machine %s, paired with %s\n", cfg.Name, cfg.URL)
	fmt.Fprintf(w, "Backs up %v every %d hours, without %v\n", cfg.Settings.Paths, cfg.Settings.EveryHours, cfg.Settings.Excludes)
	switch l := cfg.Last; {
	case l == nil:
		fmt.Fprintln(w, "No backup yet")
	case l.OK:
		fmt.Fprintf(w, "Last backup %s: %d files new, %d changed, %d bytes added\n", l.End.Local().Format(time.DateTime), l.FilesNew, l.FilesChanged, l.DataAdded)
	default:
		fmt.Fprintf(w, "Last backup %s failed: %s\n", l.End.Local().Format(time.DateTime), l.Error)
	}
	return nil
}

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
	if runtime.GOOS != "linux" {
		return fmt.Errorf("installing as a service works on Linux for now; on %s, run byonas-agent pair and byonas-agent run", runtime.GOOS)
	}
	if os.Geteuid() != 0 {
		return errors.New("install as root (sudo), so the agent can read every user's files")
	}
	if _, err := agent.FindRestic(); err != nil {
		return err
	}
	if _, err := agent.Load(dirs); err != nil {
		if _, err := pair(ctx, dirs, args); err != nil {
			return err
		}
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
	fmt.Println("byonas-agent runs as a service now (systemctl status byonas-agent). The first backup starts within a minute.")
	return nil
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	tmp := to + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, to)
}

func uninstall(ctx context.Context) error {
	if runtime.GOOS != "linux" {
		return fmt.Errorf("on %s there is no service to remove yet", runtime.GOOS)
	}
	exec.CommandContext(ctx, "systemctl", "disable", "--now", "byonas-agent.service").Run()
	if err := os.Remove(unitFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	exec.CommandContext(ctx, "systemctl", "daemon-reload").Run()
	fmt.Println("The service is removed. The config stays in", agent.SystemDirs().Config, "and the backups stay on the NAS.")
	return nil
}

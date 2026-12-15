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
	"os/signal"
	"path/filepath"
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
		if errors.Is(err, agent.ErrRestart) {
			err = restart()
		}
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
	if ok, err := runService(log, dirs); ok {
		return err
	}
	return runAgent(ctx, log, dirs)
}

// runAgent runs the agent until ctx ends; ErrRestart when it updated
// itself, which a service hands back to its service manager.
func runAgent(ctx context.Context, log *slog.Logger, dirs agent.Dirs) error {
	restic, err := agent.Restic(ctx, exeDir())
	if err != nil {
		return err
	}
	a, err := agent.New(log, dirs, restic)
	if err != nil {
		return err
	}
	log.Info("byonas-agent started", "version", agent.Version, "restic", restic)
	return a.Run(ctx)
}

// exeDir is the folder of this program, where the agent keeps its restic
// on systems without a restic package.
func exeDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	return filepath.Dir(exe)
}

func backupOnce(ctx context.Context, log *slog.Logger, dirs agent.Dirs) error {
	restic, err := agent.Restic(ctx, exeDir())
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

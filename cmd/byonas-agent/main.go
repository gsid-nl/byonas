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
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/agent"
)

const usage = `byonas-agent backs up this machine to a NAS with byonas.

  byonas-agent install -url URL -code CODE [-fingerprint SHA256]
        pair with byonas and run as a system service (as root); on a machine
        that is paired already, without -url and -code: only install
  byonas-agent pair -url URL -code CODE [-fingerprint SHA256]
        only pair: write the config and stop the service, start nothing
  byonas-agent run       check in with byonas and back up when due (the service)
  byonas-agent backup    back up once now, in the foreground
  byonas-agent status [-json]
        how the backups and folder syncs of this machine go (any user)
  byonas-agent vpn [auto|off]
        the way home from outside, once byonas allows it: on by itself when
        this machine is away (auto), or switched off (any user)
  byonas-agent tray      the tray icon, which also says when something needs you
  byonas-agent uninstall stop and remove the service; the backups on the NAS stay
  byonas-agent version
`

func main() {
	// byonas-agent-tray.exe, from the Run key, is the tray (see
	// tray_windows.go).
	if len(os.Args) == 1 && strings.HasPrefix(strings.ToLower(filepath.Base(os.Args[0])), "byonas-agent-tray") {
		os.Args = append(os.Args, "tray")
	}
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
		err = pair(ctx, dirs, os.Args[2:])
	case "run":
		err = run(ctx, log, dirs)
		if errors.Is(err, agent.ErrRestart) {
			err = restart()
		}
	case "backup":
		err = backupOnce(ctx, log, dirs)
	case "tray":
		err = tray(ctx, dirs)
	case "status":
		err = status(os.Stdout, dirs, os.Args[2:])
	case "vpn":
		err = vpn(ctx, os.Stdout, dirs, os.Args[2:])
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

// pair pairs this machine with the code in args. One that is paired already
// gets the new pairing in place of the old one, but only when the code
// worked.
func pair(ctx context.Context, dirs agent.Dirs, args []string) error {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	url := fs.String("url", "", "byonas's address, such as https://nas.home")
	code := fs.String("code", "", "the code from the Backups page")
	fp := fs.String("fingerprint", "", "SHA-256 of the NAS's certificate, when it is self-signed")
	fs.Parse(args)
	if *url == "" || *code == "" {
		return errors.New("give -url and -code, as the Backups page shows them")
	}
	again := agent.Paired(dirs)
	cfg, err := agent.Pair(ctx, *url, *code, *fp)
	if err != nil {
		if again {
			return fmt.Errorf("%w\nThis machine stays paired as it was. To install the agent and keep that, leave -url and -code out", err)
		}
		return err
	}
	if again {
		// The running agent could write its old config back.
		if err := stopAgent(ctx); err != nil {
			return err
		}
	}
	if err := cfg.Replace(dirs); err != nil {
		if again {
			return fmt.Errorf("%w\nThe agent is stopped: byonas-agent install, without -url and -code, starts it again", err)
		}
		return err
	}
	fmt.Printf("Paired as %s with %s. Backs up: %v.\n", cfg.Name, cfg.URL, cfg.Settings.Paths)
	return nil
}

// pairForInstall pairs when install got a code, or when this machine is
// not paired yet.
func pairForInstall(ctx context.Context, dirs agent.Dirs, args []string) error {
	if len(args) == 0 {
		if _, err := agent.Load(dirs); err == nil {
			return nil
		}
	}
	return pair(ctx, dirs, args)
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
	ensureTray(log)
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

func status(w io.Writer, dirs agent.Dirs, args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "print what the service wrote, as JSON")
	fs.Parse(args)
	s, err := agent.ReadStatus(dirs)
	if err == nil && s.Stale {
		err = fmt.Errorf("%w: it last wrote its status %s", agent.ErrNoStatus, agent.When(s.Written, time.Now()))
	}
	if err != nil {
		if !errors.Is(err, agent.ErrNoStatus) {
			return err
		}
		// What the config says, for root.
		if cfg, cerr := agent.Load(dirs); cerr == nil && !*asJSON {
			fmt.Fprintf(w, "%s, backs up to %s\n", cfg.Name, cfg.URL)
			if l := cfg.Last; l != nil {
				if l.OK {
					fmt.Fprintf(w, "Last backup %s\n", agent.When(l.End, time.Now()))
				} else {
					fmt.Fprintf(w, "The last backup (%s) failed: %s\n", agent.When(l.End, time.Now()), l.Error)
				}
			}
		}
		return fmt.Errorf("%w (%s)", err, startHint)
	}
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(s)
	}
	now := time.Now()
	fmt.Fprintf(w, "%s, backs up to %s\n", s.Name, s.URL)
	if level, head := s.Headline(now); level == agent.LevelOK {
		fmt.Fprintln(w, head)
	}
	for _, l := range append(s.Lines(now), s.About(now)...) {
		fmt.Fprintf(w, "  %s\n", l.Text)
	}
	return nil
}

// vpn switches the VPN, and says how it goes.
func vpn(ctx context.Context, w io.Writer, dirs agent.Dirs, args []string) error {
	if len(args) > 1 || len(args) == 1 && args[0] != "auto" && args[0] != "off" {
		return errors.New("byonas-agent vpn, vpn auto or vpn off")
	}
	if len(args) == 1 {
		if err := agent.Ask(ctx, dirs, agent.Control{VPN: args[0]}); err != nil {
			return err
		}
		if args[0] == "off" {
			fmt.Fprintln(w, "The VPN stays off.")
		} else {
			fmt.Fprintln(w, "The VPN turns on by itself when this machine is away from home.")
		}
		return nil
	}
	s, err := agent.ReadStatus(dirs)
	if err != nil {
		return err
	}
	if s.VPN == nil {
		return agent.ErrNoVPN
	}
	for _, l := range s.Lines(time.Now()) {
		if strings.HasPrefix(l.Text, "VPN: ") {
			fmt.Fprintln(w, strings.TrimPrefix(l.Text, "VPN: "))
		}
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

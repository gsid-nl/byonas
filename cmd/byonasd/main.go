// byonasd is the part of byonas that runs as root. It listens on a unix socket
// only, and does nothing but the actions registered below.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/alerts"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/cloudsync"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/dyndns"
	"github.com/gsid-nl/byonas/internal/foldersync"
	"github.com/gsid-nl/byonas/internal/gpu"
	"github.com/gsid-nl/byonas/internal/hardware"
	"github.com/gsid-nl/byonas/internal/login"
	"github.com/gsid-nl/byonas/internal/mdraid"
	"github.com/gsid-nl/byonas/internal/mounts"
	"github.com/gsid-nl/byonas/internal/netconf"
	"github.com/gsid-nl/byonas/internal/network"
	"github.com/gsid-nl/byonas/internal/nextcloud"
	"github.com/gsid-nl/byonas/internal/offsite"
	"github.com/gsid-nl/byonas/internal/openvpn"
	"github.com/gsid-nl/byonas/internal/overview"
	"github.com/gsid-nl/byonas/internal/power"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/services"
	"github.com/gsid-nl/byonas/internal/shares"
	"github.com/gsid-nl/byonas/internal/smb"
	"github.com/gsid-nl/byonas/internal/spotlight"
	"github.com/gsid-nl/byonas/internal/stacks"
	"github.com/gsid-nl/byonas/internal/statedir"
	"github.com/gsid-nl/byonas/internal/storage"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/internal/updates"
	"github.com/gsid-nl/byonas/internal/wireguard"
	"github.com/gsid-nl/byonas/internal/zfs"
)

func main() {
	socket := flag.String("socket", "/run/byonas/byonasd.sock", "unix socket to listen on")
	group := flag.String("group", "byonas", "group that may use the socket (byonas-web runs in it)")
	adminGroup := flag.String("admin-group", "sudo", "group whose members may log in to byonas")
	pamService := flag.String("pam-service", "byonas", "PAM service for logins (/etc/pam.d/<name>)")
	readOnly := flag.Bool("read-only", false, "show everything, change nothing: every action that would change the system is refused, and -snapshot-run does nothing")
	snapshotRun := flag.Bool("snapshot-run", false, "take and prune automatic snapshots once, then exit ("+schedule.Unit+".timer runs this every hour)")
	offsiteRun := flag.Bool("offsite-run", false, "make the off-site copy of this NAS once, then exit (byonas-offsite.service, which byonas-offsite.timer starts every day)")
	backupRun := flag.Bool("backup-run", false, "give restic-rest-server the current certificate and run the retention of every machine's backups once, then exit (byonas-backup.timer runs this every day)")
	fetchUpdate := flag.String("fetch-update", "", "download the package of this byonas `release` and check its signature, then exit (the update button runs this before apt)")
	flag.Parse()

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if os.Geteuid() == 0 {
		statedir.Move(log)
	}
	if *backupRun {
		if *readOnly {
			log.Info("read-only: no backups removed")
			return
		}
		os.Exit(runBackup(log))
	}
	if *offsiteRun {
		if *readOnly {
			log.Info("read-only: no off-site copy made")
			return
		}
		os.Exit(runOffsite(log))
	}
	if *snapshotRun {
		if *readOnly {
			log.Info("read-only: no snapshots taken or removed")
			return
		}
		os.Exit(runSchedule(log))
	}
	if *fetchUpdate != "" {
		os.Exit(runFetchUpdate(log, *fetchUpdate))
	}
	logins := login.NewChecker(log, *pamService, *adminGroup)
	if err := run(log, *socket, *group, logins, *readOnly); err != nil {
		log.Error("byonasd stopped", "err", err)
		os.Exit(1)
	}
}

// runSchedule is one run of the automatic snapshot schedule.
func runSchedule(log *slog.Logger) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := schedule.Run(ctx, log, schedule.System, time.Now()); err != nil {
		log.Error("snapshot run", "err", err)
		return 1
	}
	return 0
}

// runBackup is one daily run of the backups of other machines.
func runBackup(log *slog.Logger) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := backup.NewManager(log).Run(ctx); err != nil {
		log.Error("backup run", "err", err)
		return 1
	}
	return 0
}

// runFetchUpdate downloads and checks the package of a byonas release. What it
// says goes to the log of the update, which the page shows.
func runFetchUpdate(log *slog.Logger, v string) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	fmt.Printf("Downloading byonas %s\n", v)
	file, err := updates.NewSelf(log, updates.NewManager(log)).Fetch(ctx, v)
	if err != nil {
		fmt.Println("The update stops here, nothing is installed:", err)
		return 1
	}
	fmt.Printf("%s: the signature and the checksum are good\n", file)
	return 0
}

// runOffsite is one off-site copy of this NAS.
func runOffsite(log *slog.Logger) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := offsite.NewManager(log).Run(ctx); err != nil {
		log.Error("off-site copy", "err", err)
		return 1
	}
	return 0
}

func run(log *slog.Logger, socket, group string, logins *login.Checker, readOnly bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	ln, err := listen(socket, group, log)
	if err != nil {
		return err
	}

	srv := rpc.NewServer(log, 2*time.Minute)
	// The processor's use is the share busy between two samples.
	hw := hardware.NewReader()
	go hw.Run(ctx, 5*time.Second)
	mail := register(log, srv, logins, hw)
	go watch(ctx, log, srv, mail)
	srv.Handle("daemon.mode", func(context.Context, json.RawMessage) (any, error) {
		return struct {
			ReadOnly bool `json:"read_only"`
		}{readOnly}, nil
	})
	if readOnly {
		srv.ReadOnly(reads...)
		log.Info("read-only: only actions that change nothing run")
	}

	log.Info("listening", "socket", socket)
	return srv.Serve(ctx, ln)
}

// reads are the actions that change nothing: with -read-only, the only
// ones byonasd runs. auth.login and auth.account check a login.
var reads = []string{
	"daemon.mode", "auth.login", "auth.account",
	"system.info", "hardware.info", "hardware.history", "hardware.disks", "gpu.status",
	"pools.list", "pools.schedules", "arrays.list", "filesystems.list", "datasets.list", "snapshots.list", "snapshots.status",
	"disks.list", "disks.seen", "services.list", "services.logs", "updates.status", "packages.job", "byonas.status", "byonas.check",
	"network.status", "netconf.list", "wireguard.list", "vpnserver.status", "dyndns.status", "openvpn.list", "openvpn.logs",
	"alerts.status", "shares.list", "smb.list", "power.status", "backup.status", "backup.snapshots", "backup.ls", "backup.dump", "cloudsync.status", "offsite.status", "offsite.recovery", "foldersync.syncs", "foldersync.watch",
	"stacks.list", "stacks.logs", "stacks.compose", "stacks.versions", "stacks.image", "stacks.search", "nextcloud.status", "nextcloud.folders",
	// byonas's own certificate: its files in /etc/byonas and a TXT record
	// at the DNS provider, nothing of the system.
	"certs.status", "certs.set", "certs.renew",
}

// register is the complete list of what byonasd will do. Adding an action is
// a deliberate change to this function, never something a request can cause.
func register(log *slog.Logger, srv *rpc.Server, logins *login.Checker, hw *hardware.Reader) *alerts.Manager {
	srv.Handle("auth.login", logins.Handle)
	srv.Handle("auth.account", logins.HandleAccount)
	srv.Handle("auth.name", logins.HandleName())
	srv.Handle("auth.password", logins.HandlePassword())
	storageActions := storage.New(log)
	srv.Handle("pools.scrub", storageActions.HandleScrub)
	srv.Handle("pools.create", storageActions.HandleCreatePool)
	srv.Handle("pools.grow", storageActions.HandleGrowPool)
	srv.Handle("pools.replace", storageActions.HandleReplace)
	srv.Handle("pools.offline", storageActions.HandleOffline)
	srv.Handle("pools.online", storageActions.HandleOnline)
	srv.Handle("pools.clear", storageActions.HandleClear)
	srv.Handle("pools.remove", storageActions.HandleRemove)
	srv.Handle("pools.schedules", storageActions.HandleSchedules)
	srv.Handle("pools.schedule", storageActions.HandleSchedule)
	srv.Handle("pools.settings", storageActions.HandleSettings)
	srv.Handle("pools.expand", storageActions.HandleExpand)
	srv.Handle("datasets.list", storageActions.HandleListDatasets)
	srv.Handle("datasets.create", storageActions.HandleCreate)
	srv.Handle("datasets.set", storageActions.HandleSet)
	srv.Handle("datasets.destroy", storageActions.HandleDestroy)
	srv.Handle("snapshots.list", storageActions.HandleListSnapshots)
	srv.Handle("snapshots.create", storageActions.HandleSnapshot)
	srv.Handle("snapshots.destroy", storageActions.HandleDestroySnapshot)
	srv.Handle("snapshots.status", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return schedule.ReadStatus(ctx)
	})
	units := services.NewManager(log)
	srv.Handle("services.list", units.HandleList)
	srv.Handle("services.action", units.HandleAction)
	srv.Handle("services.logs", units.HandleLogs)
	apt := updates.NewManager(log)
	srv.Handle("updates.status", apt.HandleStatus)
	srv.Handle("updates.refresh", apt.HandleRefresh)
	srv.Handle("updates.install", apt.HandleInstall)
	srv.Handle("packages.install", apt.HandlePackageInstall)
	srv.Handle("packages.job", apt.HandleJob)
	srv.Handle("updates.auto", apt.HandleAuto)
	srv.Handle("updates.reboot", apt.HandleReboot)
	own := updates.NewSelf(log, apt)
	srv.Handle("byonas.status", own.HandleStatus)
	srv.Handle("byonas.check", own.HandleCheck)
	srv.Handle("byonas.auto", own.HandleAuto)
	srv.Handle("byonas.update", own.HandleUpdate)
	go own.Run(context.Background())
	srv.Handle("network.status", network.NewReader().HandleStatus)
	nc := netconf.NewManager(log)
	srv.Handle("netconf.list", nc.HandleList)
	srv.Handle("netconf.set", nc.HandleSet)
	srv.Handle("netconf.bond", nc.HandleBond)
	srv.Handle("netconf.unbond", nc.HandleUnbond)
	srv.Handle("netconf.release", nc.HandleRelease)
	srv.Handle("netconf.confirm", nc.HandleConfirm)
	srv.Handle("netconf.undo", nc.HandleUndo)
	// A change still pending after a restart had its rollback timer die
	// with the old boot: take it back.
	go nc.Recover(context.Background())
	acme := certs.NewManager(log)
	srv.Handle("certs.status", acme.HandleStatus)
	srv.Handle("certs.set", acme.HandleSet)
	srv.Handle("certs.renew", acme.HandleRenew)
	// Dynamic DNS, with the DNS provider's API of the certificate.
	dyn := dyndns.NewManager(log, acme)
	srv.Handle("dyndns.status", dyn.HandleStatus)
	srv.Handle("dyndns.set", dyn.HandleSet)
	go dyn.Run(context.Background())
	wg := wireguard.NewManager(log)
	srv.Handle("wireguard.list", wg.HandleList)
	srv.Handle("wireguard.set", wg.HandleSet)
	srv.Handle("wireguard.import", wg.HandleImport)
	srv.Handle("wireguard.turn", wg.HandleTurn)
	srv.Handle("wireguard.keep", wg.HandleKeep)
	srv.Handle("wireguard.boot", wg.HandleBoot)
	srv.Handle("wireguard.delete", wg.HandleDelete)
	vpn := wireguard.NewServer(wg)
	srv.Handle("vpnserver.status", vpn.HandleStatus)
	srv.Handle("vpnserver.set", vpn.HandleSet)
	srv.Handle("vpnserver.turn", vpn.HandleTurn)
	srv.Handle("vpnserver.device", vpn.HandleDevice)
	srv.Handle("vpnserver.remove", vpn.HandleRemove)
	srv.Handle("vpnserver.allow", vpn.HandleAllow)
	srv.Handle("vpnserver.agent", vpn.HandleAgent)
	ovpn := openvpn.NewManager(log)
	srv.Handle("openvpn.list", ovpn.HandleList)
	srv.Handle("openvpn.import", ovpn.HandleImport)
	srv.Handle("openvpn.login", ovpn.HandleLogin)
	srv.Handle("openvpn.turn", ovpn.HandleTurn)
	srv.Handle("openvpn.keep", ovpn.HandleKeep)
	srv.Handle("openvpn.boot", ovpn.HandleBoot)
	srv.Handle("openvpn.delete", ovpn.HandleDelete)
	srv.Handle("openvpn.logs", ovpn.HandleLogs)
	mail := alerts.NewManager(log)
	mail.Schedules = storageActions.Schedules
	srv.Handle("alerts.status", mail.HandleStatus)
	srv.Handle("alerts.mail", mail.HandleMail)
	srv.Handle("alerts.scrubs", mail.HandleScrubs)
	srv.Handle("alerts.test", mail.HandleTest)
	srv.Handle("alerts.smartd", mail.HandleSmartd)
	srv.Handle("alerts.smartd.nvme", mail.HandleSmartdNVMe)
	backups := backup.NewManager(log)
	srv.Handle("backup.status", backups.HandleStatus)
	srv.Handle("backup.setup", backups.HandleSetup)
	srv.Handle("backup.add", backups.HandleAdd)
	srv.Handle("backup.remove", backups.HandleRemove)
	srv.Handle("backup.snapshots", backups.HandleSnapshots)
	srv.Handle("backup.ls", backups.HandleList)
	srv.HandleStream("backup.dump", backups.HandleDump)
	// Folder sync: the folders on the NAS that agents keep in sync.
	folders := foldersync.NewStore(log)
	fh := folders.Handlers()
	for _, name := range []string{"foldersync.syncs", "foldersync.add", "foldersync.remove", "foldersync.pause",
		"foldersync.allow", "foldersync.list", "foldersync.hash", "foldersync.mkdir", "foldersync.delete"} {
		srv.Handle(name, fh[name])
	}
	srv.HandleStream("foldersync.get", folders.HandleGet)
	srv.HandleStream("foldersync.watch", folders.HandleWatch)
	srv.HandleUpload("foldersync.put", folders.HandlePut)
	go folders.Run(context.Background())
	off := offsite.NewManager(log)
	srv.Handle("offsite.status", off.HandleStatus)
	srv.Handle("offsite.key", off.HandleKey)
	srv.Handle("offsite.setup", off.HandleSetup)
	srv.Handle("offsite.update", off.HandleUpdate)
	srv.Handle("offsite.remove", off.HandleRemove)
	srv.Handle("offsite.run", off.HandleStart)
	srv.Handle("offsite.stop", off.HandleStop)
	srv.Handle("offsite.recovery", off.HandleRecovery)
	clouds := cloudsync.NewManager(log)
	srv.Handle("cloudsync.status", clouds.HandleStatus)
	srv.Handle("cloudsync.account.add", clouds.HandleAddAccount)
	srv.Handle("cloudsync.account.token", clouds.HandleToken)
	srv.Handle("cloudsync.account.remove", clouds.HandleRemoveAccount)
	srv.Handle("cloudsync.task.save", clouds.HandleSaveTask)
	srv.Handle("cloudsync.task.remove", clouds.HandleRemoveTask)
	srv.Handle("cloudsync.run", clouds.HandleRun)
	pw := power.NewManager(log)
	srv.Handle("power.status", pw.HandleStatus)
	srv.Handle("power.set", pw.HandleSet)
	nfs := shares.NewManager(log)
	srv.Handle("shares.list", nfs.HandleList)
	srv.Handle("shares.set", nfs.HandleSet)
	srv.Handle("shares.delete", nfs.HandleDelete)
	samba := smb.NewManager(log)
	search := spotlight.NewService(log, samba.SearchFolders)
	samba.Search, samba.Changed = search.Status, search.Changed
	go search.Run(context.Background())
	srv.Handle("smb.list", samba.HandleList)
	srv.Handle("smb.set", samba.HandleSet)
	srv.Handle("smb.delete", samba.HandleDelete)
	srv.Handle("smb.password", samba.HandlePassword)
	srv.Handle("smb.unuser", samba.HandleUnuser)
	srv.Handle("smb.account.add", samba.HandleAddAccount())
	srv.Handle("smb.account.delete", samba.HandleDeleteAccount())
	srv.Handle("smb.group.add", samba.HandleAddGroup())
	srv.Handle("smb.group.members", samba.HandleSetMembers())
	srv.Handle("smb.group.delete", samba.HandleDeleteGroup())
	apps := stacks.NewManager(log)
	srv.Handle("stacks.list", apps.HandleList)
	srv.Handle("stacks.action", apps.HandleAction)
	srv.Handle("stacks.check", apps.HandleCheck)
	srv.Handle("stacks.logs", apps.HandleLogs)
	srv.Handle("stacks.compose", apps.HandleCompose)
	srv.Handle("stacks.versions", apps.HandleVersions)
	srv.Handle("stacks.image", apps.HandleImage)
	srv.Handle("stacks.search", apps.HandleSearch)
	srv.Handle("stacks.save", apps.HandleSave)
	srv.Handle("stacks.create", apps.HandleCreate)
	cloud := nextcloud.NewManager(log, apps, acme)
	acme.Saved = cloud.CertSaved
	// Before an update of Nextcloud: a database dump and a snapshot.
	apps.Before = map[string]func(context.Context, string, io.Writer) error{nextcloud.Name: cloud.BeforeAction}
	go acme.Run(context.Background()) // after Saved is set: it calls it
	srv.Handle("nextcloud.install", cloud.HandleInstall)
	srv.Handle("nextcloud.status", cloud.HandleStatus)
	srv.Handle("nextcloud.folders", cloud.HandleFolders)
	srv.Handle("nextcloud.folder.add", cloud.HandleAddFolder)
	srv.Handle("nextcloud.folder.remove", cloud.HandleRemoveFolder)
	srv.Handle("nextcloud.major", cloud.HandleMajor)
	diskActions := disks.NewActions(log)
	storageActions.Seen = diskActions.Seen
	go func() {
		// So that a disk that fails before anyone opens Disks is still
		// named by its maker and serial number.
		if list, err := disks.Uses(context.Background()); err == nil {
			diskActions.Seen.Note(list)
		}
	}()
	srv.Handle("disks.list", diskActions.HandleList)
	srv.Handle("disks.seen", diskActions.HandleSeen)
	srv.Handle("disks.test", diskActions.HandleTest)
	srv.Handle("disks.erase", diskActions.HandleErase)
	srv.Handle("system.info", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return system.Read(), nil
	})
	srv.Handle("hardware.info", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return hw.Read(ctx), nil
	})
	srv.Handle("hardware.disks", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return hw.Activity(), nil
	})
	srv.Handle("gpu.status", gpu.NewChecker(hw).HandleStatus)
	srv.Handle("hardware.history", func(ctx context.Context, args json.RawMessage) (any, error) {
		var a hardware.HistoryArgs
		if err := rpc.DecodeArgs(args, &a); err != nil {
			return nil, err
		}
		if a.Range != "hour" && a.Range != "day" {
			return nil, rpc.BadRequest("range is hour or day")
		}
		return hw.History(a.Range), nil
	})
	srv.Handle("pools.list", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return zfs.ListPools(ctx)
	})
	srv.Handle("arrays.list", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return mdraid.List()
	})
	srv.Handle("filesystems.list", func(ctx context.Context, args json.RawMessage) (any, error) {
		if err := rpc.DecodeArgs(args, &struct{}{}); err != nil {
			return nil, err
		}
		return mounts.List()
	})
	return mail
}

// listen creates the socket with mode 0660, owned by root and group. A socket
// left over from an earlier run is removed first; anything else at that path
// is not touched.
func listen(socket, group string, log *slog.Logger) (net.Listener, error) {
	if fi, err := os.Lstat(socket); err == nil {
		if fi.Mode()&fs.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", socket)
		}
		if err := os.Remove(socket); err != nil {
			return nil, err
		}
	}

	old := syscall.Umask(0o117)
	ln, err := net.Listen("unix", socket)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}

	gid, err := lookupGroup(group)
	switch {
	case err == nil:
		if err := os.Chown(socket, 0, gid); err != nil {
			ln.Close()
			return nil, fmt.Errorf("giving the socket to group %s: %w", group, err)
		}
	case os.Geteuid() != 0:
		// Development: running as yourself, the socket is yours already.
		log.Warn("group not found, socket stays with the current user", "group", group)
	default:
		ln.Close()
		return nil, fmt.Errorf("group %s: %w", group, err)
	}
	return ln, nil
}

func lookupGroup(name string) (int, error) {
	g, err := user.LookupGroup(name)
	if err != nil {
		var unknown user.UnknownGroupError
		if errors.As(err, &unknown) {
			return 0, fmt.Errorf("no such group")
		}
		return 0, err
	}
	return strconv.Atoi(g.Gid)
}

// watch mails the alerts nothing else mails (overview.Critical): once an
// hour, the first time a few minutes after byonasd starts, so a reboot
// does not mail before the pools are imported. It reads through the
// actions the pages use, so also with -read-only: a mail changes nothing.
func watch(ctx context.Context, log *slog.Logger, srv *rpc.Server, mail *alerts.Manager) {
	t := time.NewTimer(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		check, cancel := context.WithTimeout(ctx, 10*time.Minute)
		in, err := overview.Gather(check, srv.Call)
		if err == nil {
			c := overview.Critical(in)
			host := in.System.FQDN
			if in.Cert != nil && in.Cert.Host != "" {
				host = in.Cert.Host
			}
			if host == "" {
				host = in.System.Hostname
			}
			c.Link = "https://" + host + "/#alerts"
			err = mail.Watch(check, time.Now(), c)
		}
		cancel()
		if err != nil {
			log.Warn("alert watch", "err", err)
		}
		t.Reset(time.Hour)
	}
}

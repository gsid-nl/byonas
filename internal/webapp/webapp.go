// Package webapp is the HTTP side of byonas-web: a small JSON API that asks
// byonasd for everything, and the embedded Vue app. Every API call except
// login needs a session; the app itself (static files) does not.
package webapp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/agentproto"
	"github.com/gsid-nl/byonas/internal/alerts"
	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/cloudsync"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/netconf"
	"github.com/gsid-nl/byonas/internal/nextcloud"
	"github.com/gsid-nl/byonas/internal/offsite"
	"github.com/gsid-nl/byonas/internal/openvpn"
	"github.com/gsid-nl/byonas/internal/overview"
	"github.com/gsid-nl/byonas/internal/passkey"
	"github.com/gsid-nl/byonas/internal/power"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/services"
	"github.com/gsid-nl/byonas/internal/shares"
	"github.com/gsid-nl/byonas/internal/smb"
	"github.com/gsid-nl/byonas/internal/stacks"
	"github.com/gsid-nl/byonas/internal/storage"
	"github.com/gsid-nl/byonas/internal/updates"
	"github.com/gsid-nl/byonas/internal/version"
	"github.com/gsid-nl/byonas/internal/wireguard"
	"github.com/gsid-nl/byonas/web"
)

// callTimeout bounds one page load. zpool answers in milliseconds; a pool
// that takes longer than this is itself something to show.
const callTimeout = 30 * time.Second

type app struct {
	log         *slog.Logger
	daemon      *rpc.Client
	static      fs.FS
	sessions    *sessions
	throttle    *throttle
	loginSlots  chan struct{}
	passkeys    *passkey.Store
	passkeyHost func(host string) bool
	ceremonies  *ceremonies
	agents      *agentStore
	// certFingerprint is the SHA-256 of the certificate served for a host.
	certFingerprint func(host string) string
	certKeyPin      func(host string) string
	repoTLS         repoTLSCache
	agentDir        string
	// agentHashes: the sha256 of each agent build, by file name, kept
	// while its size and time stay the same.
	hashMu      sync.Mutex
	agentHashes map[string]hashedFile
	// agentVersion is the version of the agents byonas serves: its own.
	agentVersion string
}

// Options configure the handler.
type Options struct {
	// Socket is byonasd's unix socket.
	Socket string
	// Passkeys is the passkey store; nil turns passkeys off.
	Passkeys *passkey.Store
	// PasskeyHost reports whether the browser trusts this host name (the
	// certificate covers it, or it is localhost): only there can passkeys
	// work. nil turns passkeys off.
	PasskeyHost func(host string) bool
	// SessionFile keeps sessions over a restart; "" keeps them in memory
	// only.
	SessionFile string
	// AgentFile keeps the machines that run byonas-agent; "" keeps them in
	// memory only.
	AgentFile string
	// CertFingerprint is the SHA-256 (hex) of the certificate served for a
	// host name, for agents that pin it; nil without TLS.
	CertFingerprint func(host string) string
	// CertKeyPin is the SHA-256 (hex) of the public key of that
	// certificate, which a renewed self-signed certificate keeps.
	CertKeyPin func(host string) string
	// RepoCert is the backup server's certificate (PEM); "" without one.
	// Default: the one byonasd gives the server (backup.TLSDir).
	RepoCert string
	// AgentDir holds the byonas-agent builds the Backups page offers.
	AgentDir string
}

// NewHandler returns the complete handler: /api/* and the app around it.
func NewHandler(log *slog.Logger, opts Options) http.Handler {
	h, a := newApp(log, &rpc.Client{Socket: opts.Socket}, web.Dist(), opts)
	go a.watchSyncs(context.Background())
	return h
}

func newHandler(log *slog.Logger, daemon *rpc.Client, static fs.FS, opts Options) http.Handler {
	h, _ := newApp(log, daemon, static, opts)
	return h
}

func newApp(log *slog.Logger, daemon *rpc.Client, static fs.FS, opts Options) (http.Handler, *app) {
	a := &app{
		log:         log,
		daemon:      daemon,
		static:      static,
		sessions:    openSessions(log, opts.SessionFile),
		throttle:    newThrottle(),
		loginSlots:  make(chan struct{}, maxConcurrentLogins),
		passkeys:    opts.Passkeys,
		passkeyHost: opts.PasskeyHost,
		ceremonies:  &ceremonies{m: map[string]*ceremony{}},
		agents:      openAgents(log, opts.AgentFile),

		certFingerprint: opts.CertFingerprint,
		certKeyPin:      opts.CertKeyPin,
		repoTLS:         repoTLSCache{file: cmp.Or(opts.RepoCert, filepath.Join(backup.TLSDir, "cert.pem"))},
		agentDir:        opts.AgentDir,
		agentVersion:    version.Version,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", a.login)
	mux.HandleFunc("POST /api/logout", a.logout)
	mux.HandleFunc("GET /api/session", a.session)
	mux.HandleFunc("GET /api/passkeys/available", a.passkeysAvailable)
	mux.HandleFunc("POST /api/passkeys/login/begin", a.loginBegin)
	mux.HandleFunc("POST /api/passkeys/login/finish", a.loginFinish)
	mux.HandleFunc("GET /api/passkeys", a.requireSession(a.listPasskeys))
	mux.HandleFunc("POST /api/passkeys/register/begin", a.requireSession(a.registerBegin))
	mux.HandleFunc("POST /api/passkeys/register/finish", a.requireSession(a.registerFinish))
	mux.HandleFunc("DELETE /api/passkeys/{id}", a.requireSession(a.deletePasskey))
	mux.HandleFunc("GET /api/overview", a.requireSession(a.overview))
	mux.HandleFunc("GET /api/profile", a.requireSession(a.profile))
	mux.HandleFunc("PUT /api/profile/name", a.requireSession(a.profileName))
	mux.HandleFunc("PUT /api/profile/password", a.requireSession(a.profilePassword))
	mux.HandleFunc("GET /api/hardware/history", a.requireSession(a.hardwareHistory))
	mux.HandleFunc("GET /api/gpu", a.requireSession(a.gpu))
	mux.HandleFunc("GET /api/pools", a.requireSession(a.pools))
	mux.HandleFunc("GET /api/pools/schedules", a.requireSession(a.poolSchedules))
	// Each change takes its arguments from the JSON body, with the name of
	// what it changes from the path. byonasd checks them all again.
	mux.HandleFunc("POST /api/pools", a.requireSession(act[storage.CreatePoolArgs](a, "pools.create", nil)))
	mux.HandleFunc("POST /api/pools/{pool}/grow", a.requireSession(act(a, "pools.grow",
		func(v *storage.GrowArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/scrub", a.requireSession(act(a, "pools.scrub",
		func(v *storage.ScrubArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/replace", a.requireSession(act(a, "pools.replace",
		func(v *storage.ReplaceArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/offline", a.requireSession(act(a, "pools.offline",
		func(v *storage.DiskArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/online", a.requireSession(act(a, "pools.online",
		func(v *storage.DiskArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/clear", a.requireSession(act(a, "pools.clear",
		func(v *storage.ClearArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/remove", a.requireSession(act(a, "pools.remove",
		func(v *storage.RemoveArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("PUT /api/pools/{pool}/schedule", a.requireSession(act(a, "pools.schedule",
		func(v *storage.ScheduleArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("PATCH /api/pools/{pool}/settings", a.requireSession(act(a, "pools.settings",
		func(v *storage.SettingsArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("POST /api/pools/{pool}/expand", a.requireSession(act(a, "pools.expand",
		func(v *storage.ExpandArgs, r *http.Request) { v.Pool = r.PathValue("pool") })))
	mux.HandleFunc("GET /api/disks", a.requireSession(a.disks))
	mux.HandleFunc("GET /api/disks/activity", a.requireSession(a.disksActivity))
	mux.HandleFunc("GET /api/disks/seen", a.requireSession(a.disksSeen))
	mux.HandleFunc("POST /api/disks/{disk}/test", a.requireSession(act(a, "disks.test",
		func(v *disks.TestArgs, r *http.Request) { v.Disk = r.PathValue("disk") })))
	mux.HandleFunc("GET /api/services", a.requireSession(a.services))
	mux.HandleFunc("POST /api/services/{unit}/action", a.requireSession(act(a, "services.action",
		func(v *services.ActionArgs, r *http.Request) { v.Unit = r.PathValue("unit") })))
	mux.HandleFunc("GET /api/services/{unit}/logs", a.requireSession(a.serviceLogs))
	mux.HandleFunc("GET /api/updates", a.requireSession(a.updates))
	mux.HandleFunc("POST /api/updates/refresh", a.requireSession(act[struct{}](a, "updates.refresh", nil)))
	mux.HandleFunc("POST /api/updates/install", a.requireSession(act[updates.InstallArgs](a, "updates.install", nil)))
	mux.HandleFunc("POST /api/packages/install", a.requireSession(act[updates.PackageArgs](a, "packages.install", nil)))
	mux.HandleFunc("GET /api/packages/job", a.requireSession(a.packageJob))
	mux.HandleFunc("PUT /api/updates/auto", a.requireSession(act[updates.AutoArgs](a, "updates.auto", nil)))
	mux.HandleFunc("GET /api/byonas", a.requireSession(a.byonas))
	mux.HandleFunc("POST /api/byonas/check", a.requireSession(act[struct{}](a, "byonas.check", nil)))
	mux.HandleFunc("PUT /api/byonas/auto", a.requireSession(act[updates.AutoArgs](a, "byonas.auto", nil)))
	mux.HandleFunc("POST /api/byonas/update", a.requireSession(act[updates.SelfArgs](a, "byonas.update", nil)))
	mux.HandleFunc("POST /api/system/reboot", a.requireSession(act[struct{}](a, "updates.reboot", nil)))
	mux.HandleFunc("GET /api/power", a.requireSession(a.power))
	mux.HandleFunc("PUT /api/power", a.requireSession(act[power.SetArgs](a, "power.set", nil)))
	mux.HandleFunc("GET /api/network", a.requireSession(a.network))
	mux.HandleFunc("GET /api/alerts", a.requireSession(a.alerts))
	mux.HandleFunc("PUT /api/alerts/mail", a.requireSession(act[alerts.MailArgs](a, "alerts.mail", nil)))
	mux.HandleFunc("PUT /api/alerts/scrubs", a.requireSession(act[alerts.ScrubArgs](a, "alerts.scrubs", nil)))
	mux.HandleFunc("POST /api/alerts/test", a.requireSession(act[struct{}](a, "alerts.test", nil)))
	mux.HandleFunc("POST /api/alerts/smartd", a.requireSession(act[struct{}](a, "alerts.smartd", nil)))
	mux.HandleFunc("POST /api/alerts/smartd/nvme", a.requireSession(act[struct{}](a, "alerts.smartd.nvme", nil)))
	mux.HandleFunc("POST /api/disks/{disk}/erase", a.requireSession(act(a, "disks.erase",
		func(v *disks.EraseArgs, r *http.Request) { v.Disk = r.PathValue("disk") })))
	mux.HandleFunc("GET /api/backup", a.requireSession(a.backup))
	mux.HandleFunc("GET /api/foldersync", a.requireSession(a.folderSyncs))
	mux.HandleFunc("POST /api/foldersync", a.requireSession(a.folderSyncAdd))
	mux.HandleFunc("DELETE /api/foldersync/{id}", a.requireSession(a.folderSyncRemove))
	mux.HandleFunc("PUT /api/foldersync/{id}/paused", a.requireSession(a.folderSyncPause))
	mux.HandleFunc("POST /api/foldersync/{id}/allow", a.requireSession(a.folderSyncAllow))
	mux.HandleFunc("PUT /api/backup", a.requireSession(act[backup.SetupArgs](a, "backup.setup", nil)))
	mux.HandleFunc("POST /api/backup/machines", a.requireSession(a.backupAdd))
	mux.HandleFunc("DELETE /api/backup/machines/{name}", a.requireSession(a.backupRemove))
	mux.HandleFunc("POST /api/backup/machines/{name}/run", a.requireSession(a.backupRunNow))
	mux.HandleFunc("POST /api/backup/machines/{name}/stop", a.requireSession(a.backupStop))
	mux.HandleFunc("POST /api/backup/machines/{name}/folders", a.requireSession(a.backupFolders))
	mux.HandleFunc("PUT /api/backup/machines/{name}/settings", a.requireSession(a.backupSettings))
	mux.HandleFunc("POST /api/backup/pairings", a.requireSession(a.backupPair))
	mux.HandleFunc("GET /api/backup/machines/{name}/snapshots", a.requireSession(a.backupSnapshots))
	mux.HandleFunc("GET /api/backup/machines/{name}/snapshots/{snapshot}/ls", a.requireSession(a.backupList))
	mux.HandleFunc("GET /api/backup/machines/{name}/snapshots/{snapshot}/download", a.requireSession(a.backupDownload))
	mux.HandleFunc("POST /api/backup/machines/{name}/restore", a.requireSession(a.backupRestore))
	mux.HandleFunc("GET /api/offsite", a.requireSession(a.offsite))
	mux.HandleFunc("POST /api/offsite/key", a.requireSession(a.offsiteKey))
	mux.HandleFunc("POST /api/offsite", a.requireSession(act[offsite.SetupArgs](a, "offsite.setup", nil)))
	mux.HandleFunc("PUT /api/offsite", a.requireSession(act[offsite.UpdateArgs](a, "offsite.update", nil)))
	mux.HandleFunc("DELETE /api/offsite", a.requireSession(act[struct{}](a, "offsite.remove", nil)))
	mux.HandleFunc("POST /api/offsite/run", a.requireSession(act[struct{}](a, "offsite.run", nil)))
	mux.HandleFunc("POST /api/offsite/stop", a.requireSession(act[struct{}](a, "offsite.stop", nil)))
	mux.HandleFunc("GET /api/offsite/recovery", a.requireSession(a.offsiteRecovery))
	mux.HandleFunc("GET /api/cloudsync", a.requireSession(a.cloudsync))
	mux.HandleFunc("POST /api/cloudsync/accounts", a.requireSession(act[cloudsync.AccountArgs](a, "cloudsync.account.add", nil)))
	mux.HandleFunc("PUT /api/cloudsync/accounts/{name}/token", a.requireSession(act(a, "cloudsync.account.token",
		func(v *cloudsync.TokenArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("DELETE /api/cloudsync/accounts/{name}", a.requireSession(act(a, "cloudsync.account.remove",
		func(v *cloudsync.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/cloudsync/tasks/{name}", a.requireSession(act(a, "cloudsync.task.save",
		func(v *cloudsync.SaveArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("DELETE /api/cloudsync/tasks/{name}", a.requireSession(act(a, "cloudsync.task.remove",
		func(v *cloudsync.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("POST /api/cloudsync/units/{unit}/run", a.requireSession(act(a, "cloudsync.run",
		func(v *cloudsync.UnitArgs, r *http.Request) { v.Unit = r.PathValue("unit") })))
	// byonas-agent: no session, a pairing code or the machine's token.
	mux.HandleFunc("POST "+agentproto.PairPath, a.agentPair)
	mux.HandleFunc("POST "+agentproto.CheckinPath, a.agentCheckin)
	mux.HandleFunc("POST "+agentproto.SyncListPath, a.agentSyncList)
	mux.HandleFunc("POST "+agentproto.SyncHashPath, a.agentSyncHash)
	mux.HandleFunc("POST "+agentproto.SyncMkdirPath, a.agentSyncMkdir)
	mux.HandleFunc("POST "+agentproto.SyncDeletePath, a.agentSyncDelete)
	mux.HandleFunc("GET "+agentproto.SyncFilePath, a.agentSyncGet)
	mux.HandleFunc("PUT "+agentproto.SyncFilePath, a.agentSyncPut)
	mux.HandleFunc("GET /agent/{file}", a.agentDownload)
	mux.HandleFunc("GET /api/shares", a.requireSession(a.shares))
	mux.HandleFunc("PUT /api/shares/{path...}", a.requireSession(act(a, "shares.set",
		func(v *shares.SetArgs, r *http.Request) { v.Path = "/" + r.PathValue("path") })))
	mux.HandleFunc("DELETE /api/shares/{path...}", a.requireSession(act(a, "shares.delete",
		func(v *shares.PathArgs, r *http.Request) { v.Path = "/" + r.PathValue("path") })))
	mux.HandleFunc("GET /api/network/config", a.requireSession(a.netconf))
	mux.HandleFunc("PUT /api/network/config/{iface}", a.requireSession(a.netconfSet))
	mux.HandleFunc("PUT /api/network/bonds/{name}", a.requireSession(a.netconfBond))
	mux.HandleFunc("DELETE /api/network/bonds/{name}", a.requireSession(a.netconfUnbond))
	mux.HandleFunc("POST /api/network/config/{iface}/release", a.requireSession(a.netconfRelease))
	mux.HandleFunc("POST /api/network/undo", a.requireSession(act[struct{}](a, "netconf.undo", nil)))
	// No session: after an address change the browser comes back on the
	// new address, where its cookie does not go. The token, handed out
	// with the change, is the proof.
	mux.HandleFunc("POST /api/network/confirm", act(a, "netconf.confirm", func(*netconf.TokenArgs, *http.Request) {}))
	mux.HandleFunc("GET /api/certs", a.requireSession(a.certs))
	mux.HandleFunc("PUT /api/certs", a.requireSession(act[certs.SetArgs](a, "certs.set", nil)))
	mux.HandleFunc("POST /api/certs/renew", a.requireSession(act[struct{}](a, "certs.renew", nil)))
	mux.HandleFunc("GET /api/wireguard", a.requireSession(a.wireguard))
	mux.HandleFunc("PUT /api/wireguard/{name}", a.requireSession(act(a, "wireguard.set",
		func(v *wireguard.SetArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/wireguard/{name}/file", a.requireSession(act(a, "wireguard.import",
		func(v *wireguard.ImportArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/wireguard/{name}/up", a.requireSession(act(a, "wireguard.turn",
		func(v *wireguard.OnArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/wireguard/{name}/boot", a.requireSession(act(a, "wireguard.boot",
		func(v *wireguard.OnArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("POST /api/wireguard/{name}/keep", a.requireSession(act(a, "wireguard.keep",
		func(v *wireguard.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("DELETE /api/wireguard/{name}", a.requireSession(act(a, "wireguard.delete",
		func(v *wireguard.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("GET /api/vpn", a.requireSession(a.vpnServer))
	mux.HandleFunc("PUT /api/vpn", a.requireSession(a.tellAgents(act[wireguard.ServerArgs](a, "vpnserver.set", nil))))
	mux.HandleFunc("PUT /api/vpn/name", a.requireSession(a.vpnName))
	mux.HandleFunc("PUT /api/vpn/up", a.requireSession(act[wireguard.TurnArgs](a, "vpnserver.turn", nil)))
	mux.HandleFunc("POST /api/vpn/devices", a.requireSession(a.vpnDevice))
	mux.HandleFunc("DELETE /api/vpn/devices/{name}", a.requireSession(a.tellAgents(act(a, "vpnserver.remove",
		func(v *wireguard.NameArgs, r *http.Request) { v.Name = r.PathValue("name") }))))
	mux.HandleFunc("PUT /api/vpn/agents/{name}", a.requireSession(a.tellAgents(act(a, "vpnserver.allow",
		func(v *wireguard.AllowArgs, r *http.Request) { v.Agent, v.Allow = r.PathValue("name"), true }))))
	mux.HandleFunc("GET /api/openvpn", a.requireSession(a.openvpn))
	mux.HandleFunc("PUT /api/openvpn/{name}/file", a.requireSession(act(a, "openvpn.import",
		func(v *openvpn.ImportArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/openvpn/{name}/login", a.requireSession(act(a, "openvpn.login",
		func(v *openvpn.LoginArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/openvpn/{name}/up", a.requireSession(act(a, "openvpn.turn",
		func(v *openvpn.OnArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/openvpn/{name}/boot", a.requireSession(act(a, "openvpn.boot",
		func(v *openvpn.OnArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("POST /api/openvpn/{name}/keep", a.requireSession(act(a, "openvpn.keep",
		func(v *openvpn.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("DELETE /api/openvpn/{name}", a.requireSession(act(a, "openvpn.delete",
		func(v *openvpn.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("GET /api/openvpn/{name}/logs", a.requireSession(a.openvpnLogs))
	mux.HandleFunc("GET /api/smb", a.requireSession(a.smb))
	mux.HandleFunc("PUT /api/smb/shares/{name}", a.requireSession(act(a, "smb.set",
		func(v *smb.SetArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("DELETE /api/smb/shares/{name}", a.requireSession(act(a, "smb.delete",
		func(v *smb.NameArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("PUT /api/smb/users/{user}/password", a.requireSession(act(a, "smb.password",
		func(v *smb.PasswordArgs, r *http.Request) { v.User = r.PathValue("user") })))
	mux.HandleFunc("DELETE /api/smb/users/{user}", a.requireSession(act(a, "smb.unuser",
		func(v *smb.UserArgs, r *http.Request) { v.User = r.PathValue("user") })))
	mux.HandleFunc("POST /api/smb/accounts", a.requireSession(act[smb.AccountArgs](a, "smb.account.add", nil)))
	mux.HandleFunc("DELETE /api/smb/accounts/{user}", a.requireSession(act(a, "smb.account.delete",
		func(v *smb.UserArgs, r *http.Request) { v.User = r.PathValue("user") })))
	mux.HandleFunc("POST /api/smb/groups", a.requireSession(act[smb.GroupArgs](a, "smb.group.add", nil)))
	mux.HandleFunc("PUT /api/smb/groups/{group}/members", a.requireSession(act(a, "smb.group.members",
		func(v *smb.GroupArgs, r *http.Request) { v.Name = r.PathValue("group") })))
	mux.HandleFunc("DELETE /api/smb/groups/{group}", a.requireSession(act(a, "smb.group.delete",
		func(v *smb.GroupArgs, r *http.Request) { v.Name = r.PathValue("group") })))
	mux.HandleFunc("GET /api/about", a.requireSession(a.about))
	mux.HandleFunc("GET /api/nextcloud", a.requireSession(a.nextcloud))
	mux.HandleFunc("POST /api/nextcloud", a.requireSession(act[nextcloud.InstallArgs](a, "nextcloud.install", nil)))
	mux.HandleFunc("GET /api/nextcloud/folders", a.requireSession(a.nextcloudFolders))
	mux.HandleFunc("POST /api/nextcloud/folders", a.requireSession(act[nextcloud.FolderArgs](a, "nextcloud.folder.add", nil)))
	mux.HandleFunc("DELETE /api/nextcloud/folders", a.requireSession(act[nextcloud.FolderArgs](a, "nextcloud.folder.remove", nil)))
	mux.HandleFunc("POST /api/nextcloud/major", a.requireSession(act[struct{}](a, "nextcloud.major", nil)))
	mux.HandleFunc("GET /api/stacks", a.requireSession(a.stacks))
	mux.HandleFunc("POST /api/stacks", a.requireSession(act[stacks.ComposeArgs](a, "stacks.create", nil)))
	mux.HandleFunc("POST /api/stacks/check", a.requireSession(act[struct{}](a, "stacks.check", nil)))
	mux.HandleFunc("POST /api/stacks/{stack}/action", a.requireSession(act(a, "stacks.action",
		func(v *stacks.ActionArgs, r *http.Request) { v.Stack = r.PathValue("stack") })))
	mux.HandleFunc("GET /api/stacks/{stack}/logs", a.requireSession(a.stackLogs))
	mux.HandleFunc("GET /api/stacks/{stack}/compose", a.requireSession(a.stackCompose))
	mux.HandleFunc("GET /api/images/versions", a.requireSession(a.imageVersions))
	mux.HandleFunc("GET /api/images/info", a.requireSession(a.imageInfo))
	mux.HandleFunc("GET /api/images/search", a.requireSession(a.imageSearch))
	mux.HandleFunc("PUT /api/stacks/{stack}/compose", a.requireSession(act(a, "stacks.save",
		func(v *stacks.ComposeArgs, r *http.Request) { v.Stack = r.PathValue("stack") })))
	mux.HandleFunc("GET /api/datasets", a.requireSession(a.datasets))
	mux.HandleFunc("POST /api/datasets", a.requireSession(act[storage.CreateArgs](a, "datasets.create", nil)))
	mux.HandleFunc("PATCH /api/datasets/{name...}", a.requireSession(act(a, "datasets.set",
		func(v *storage.SetArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("DELETE /api/datasets/{name...}", a.requireSession(act(a, "datasets.destroy",
		func(v *storage.DestroyArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("GET /api/snapshots", a.requireSession(a.snapshots))
	mux.HandleFunc("POST /api/snapshots", a.requireSession(act[storage.SnapshotArgs](a, "snapshots.create", nil)))
	mux.HandleFunc("DELETE /api/snapshots/{name...}", a.requireSession(act(a, "snapshots.destroy",
		func(v *storage.DestroySnapshotArgs, r *http.Request) { v.Name = r.PathValue("name") })))
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, apiError{Error: "no such endpoint"})
	})
	mux.HandleFunc("/", a.spa)
	return securityHeaders(mux), a
}

type apiError struct {
	Error string `json:"error"`
	// Code is for programs, such as the agent: "changed".
	Code string `json:"code,omitempty"`
}

func (a *app) overview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), callTimeout)
	defer cancel()

	in, err := overview.Gather(ctx, a.daemon.Call)
	if err != nil {
		// Without byonasd there is nothing to show at all, not even the
		// hostname. Say so plainly instead of an empty overview.
		a.log.Warn("byonasd unreachable", "err", err)
		writeJSON(w, http.StatusServiceUnavailable, apiError{Error: "byonasd is not answering. Is the byonasd service running?"})
		return
	}
	writeJSON(w, http.StatusOK, overview.Build(in))
}

// spa serves the built app. Paths that are not a file get index.html, so the
// app can have its own routes.
func (a *app) spa(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := path.Clean(r.URL.Path)[1:]
	if name == "" {
		name = "index.html"
	}
	if fi, err := fs.Stat(a.static, name); err != nil || fi.IsDir() {
		name = "index.html"
	}
	if _, err := fs.Stat(a.static, "index.html"); errors.Is(err, fs.ErrNotExist) {
		http.Error(w, "The web app is not built into this binary. Run: make web", http.StatusNotFound)
		return
	}
	if name == "index.html" {
		// A new version must show up on the next load.
		w.Header().Set("Cache-Control", "no-cache")
	} else if path.Dir(name) == "assets" {
		// Vite puts a content hash in every file name under assets/.
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeFileFS(w, r, a.static, name)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

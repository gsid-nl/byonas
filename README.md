# byonas

**Build Your Own NAS.** A web control panel for a NAS that runs plain Debian: ZFS pools and
snapshots, disks and SMART, Docker Compose apps, NFS and SMB shares and alerts, in one place.

byonas does not ship an operating system. You install Debian yourself, on hardware you choose,
and add byonas as a package. Take it away and you still have a normal Debian machine with
normal ZFS pools and normal compose files.

ZFS is recommended, not required. byonas manages ZFS pools, datasets and snapshots; on a
machine without ZFS it still watches mdadm arrays and filesystems and tells you when something
needs attention.

Status: 0.1.0, the first release. It runs my own NAS; expect rough edges, and changes before
1.0. The plan is in [docs/plan.md](docs/plan.md); the build is written up step by step on the
[GSID blog](https://gsid.nl/en/blog).

## Installing

byonas needs Debian 13 (trixie) on amd64. Download the .deb from the
[releases page](https://github.com/gsid-nl/byonas/releases) and install it with apt, which pulls
in what it depends on:

    sudo apt install ./byonas_*_amd64.deb

Then open `https://<your NAS>:8443` and log in with an account in the `sudo` group. ZFS
(`zfsutils-linux`, from Debian's contrib) is recommended; the packages a feature needs, such as
Samba or restic, the panel offers to install when you get there.
[Installing byonas](https://gsid.nl/en/blog/byonas-installing) walks through a new machine and
through moving over from TrueNAS SCALE. To look at a NAS that already holds data without
changing anything, set `BYONASD_ARGS="-read-only"` in `/etc/default/byonasd` and restart
byonasd: every page shows, every change is refused.

## How it fits together

- **byonasd** runs as root and listens only on a unix socket (`/run/byonas/byonasd.sock`, mode
  0660, group `byonas`). It knows a fixed list of named actions, each with typed, validated
  arguments; anything else is refused. Every call is logged with the uid that made it. It
  shares the system's mount namespace (no PrivateTmp): a pool or dataset it creates is mounted
  for everyone.
- **byonas-web** runs as the unprivileged user `byonas`, serves the Vue app and a small JSON
  API, and asks byonasd for everything that needs root. It serves HTTPS on port 8443: with your
  own certificate (set in `/etc/default/byonas-web`, renewals are picked up by themselves), with
  one from Let's Encrypt that byonasd gets and renews (a DNS-01 challenge through the ClouDNS
  API, so the NAS need not be reachable from the internet), or else with a self-signed one it
  makes. Passkeys need a certificate the browser trusts.
- **Login** uses the Linux account of a member of the `sudo` group (`byonasd -admin-group` to
  change it). byonasd checks the password through PAM (`/etc/pam.d/byonas`), so account locks
  and expiry apply as for any login. Sessions survive a restart of byonas-web:
  `/var/lib/byonas/sessions.json` keeps them, as hashes of the tokens only. After a password
  login you can add passkeys (Passkeys tab), on an address the certificate covers or on
  localhost. Every passkey login asks byonasd again whether the account may log in, so locking
  or expiring the Linux account, or taking it out of the group, stops its passkeys too.
- **Pools** are made and grown only on free disks: no pool (also not an exported one), array,
  file system, mount or swap on the disk or its partitions, checked again by byonasd just
  before `zpool` runs. Disks go to `zpool` by their `/dev/disk/by-id` name, with `-f` (an old,
  unused partition table is erased) and `ashift=12`. A pool grows in
  the ways its layout allows: another mirror pair, a disk attached to a mirror or a single
  disk, RAID-Z expansion (OpenZFS 2.3) or another RAID-Z group, and cache, log or spare devices.
  A disk that only holds leftovers (a pool that is not imported, a file system nobody mounts,
  unused partitions) can be erased on the Disks tab, after typing its name: `zpool labelclear`
  for the ZFS labels, then `wipefs --all` on each partition and on the disk. byonas refuses a
  disk in use (also an LVM volume or unlocked LUKS device nothing mounts) or one that
  `/etc/fstab` or `/etc/crypttab` names. Only signatures are wiped, not the data blocks.
  Every part of these forms, and of the dataset, app, share and mail forms, explains itself in
  one panel beside the form while you are in it (on a narrow screen: under it, after its ?); for
  a choice, that is what the chosen option is good and bad at, and what the others are.
- **Apps** are Docker Compose stacks, one folder per app in `/opt/stacks` with its compose
  file, the layout Dockge uses: a machine that ran Dockge needs no migration, and byonas adds
  no files of its own. What runs is read from the Docker socket; start, stop, restart, update
  (pull, then up) and remove go through `docker compose` in the background, and the app shows
  how the last one went. An edited compose file is saved only after `docker compose config`
  accepts it. A compose file is edited as text or in a form, as the user prefers: per service
  the image, restart policy, ports, folders and environment. The form writes into the same
  YAML document (with the `yaml` library), so comments and settings it does not show stay as
  they were. Editing a compose file is root on the NAS, as it is for anyone in the docker
  group: that is why only the admin group can log in. Per container byonas shows the image's
  version (its OCI label, else `<NAME>_VERSION` in its environment, else the tag), the
  addresses Traefik or caddy-docker-proxy serve it on (from its labels), memory and CPU (from
  its cgroup, as `docker stats` counts them) and whether the registry has a newer image: byonasd
  asks Docker (`GET /distribution/<image>/json`, with Docker's own registry logins) for the
  digest the image name points to, every 6 hours while someone looks at the apps or on
  "Check for updates", and compares it with the image the container runs. Nothing is pulled
  until Update is pressed.
- **NFS shares** live in `/etc/exports`, as without byonas. byonas changes only the line of the
  share you change; comments, and lines it would not write back as they are (continued over
  several lines, a comment after them, options it does not know), stay untouched and are shown
  as such. Shares in `/etc/exports.d` (where `zfs share` writes those of datasets with
  `sharenfs`) are shown, never changed. After a change `exportfs -ra` loads the file; when it
  refuses, the old file goes back. System folders (`/etc`, `/root`, `/usr`, ...) cannot be
  shared. The NFS server itself is `nfs-kernel-server`, a suggested package: install it to share.
- **SMB shares** live in `/etc/samba/smb.conf`, as without byonas. byonas changes only the
  section of the share you change, and only sections it understands completely (path, comment,
  valid users, read only, browseable, and the group and Time Machine settings below, no comments
  inside); `[global]`, `[homes]`, printers and sections with other settings are shown and left
  alone. Before a change goes in, `testparm`
  checks the new file; then smbd reads it again. Samba keeps its own passwords: byonas sets or
  removes them (`smbpasswd`) for regular accounts (uid 1000 and up). People who only use the
  shares, such as housemates, get an account on Shares > Accounts: a Linux account that cannot
  log in (`adduser --disabled-login`, no home folder) with a Samba password and groups. A share can give new files to a group whose members may all change them (force
  group with create mask 0664 and directory mask 0775), or take Time Machine backups from Macs
  (`vfs objects = catia fruit streams_xattr`, `fruit:time machine`, an optional maximum size;
  needs `samba-vfs-modules`). Samba itself is `samba`; both are suggested packages.
- **Alerts** go by mail, the way Debian already sends them: zed (ZFS events, and scrub
  results), smartd and mdadm mail root. byonas sets up msmtp (`msmtp-mta` and `bsd-mailx`,
  suggested packages) to deliver that: the mail server and login go into the default account
  of `/etc/msmtprc` (mode 0600, as it holds the password), and `/etc/aliases` sends mail for
  root, and for any other local user, to your address. Only the settings the form shows are
  changed; other accounts, settings and comments stay. When zed has no address, it gets root.
  Whether every finished scrub is mailed or only one with problems is `ZED_NOTIFY_VERBOSE` in
  zed.rc. The Alerts tab sends a test mail the way the alerts go (`msmtp root`), says which
  program mails what and why one does not, and lists the open alerts: what the overview finds
  wrong now, so they close by themselves once fixed.
- **System** shows the apt updates (`apt-get -s dist-upgrade`, security fixes marked) and
  installs the security ones or all of them. apt runs in a transient unit,
  `byonas-apt.service` (systemd-run), not under byonasd: an upgrade that restarts byonasd must
  not take apt down with it. Its output goes to `/var/lib/byonas/apt.log`, which ends with
  apt's exit code, so the page follows the run and knows how it ended. A changed configuration
  file keeps your version, and needrestart only lists what to restart. When a newer kernel is
  installed the page asks for a reboot, and refuses it while there is no ZFS module for that
  kernel yet: the pools would not import. Automatic security updates are unattended-upgrades,
  switched in `/etc/apt/apt.conf.d/20auto-upgrades`. The services a NAS depends on, and every
  failed unit, are listed with their log; the safe ones can be started, restarted or stopped
  (byonas itself and stopping ssh are not offered). What the power button does is set in a
  logind drop-in of byonas's own.
- **Network** changes go into the files of the stack the machine already uses
  (systemd-networkd, netplan or ifupdown): addresses, gateway, DNS and bonds. Every change goes
  in with a rollback armed: unless the browser confirms it within two minutes, the old files
  come back, so a mistake cannot lock you out. WireGuard and OpenVPN clients are set up the
  Debian way (`wg-quick@` and `openvpn-client@`, a file per tunnel), with the same rollback for
  turning one on or off; OpenVPN options that would run programs on the NAS are refused.
- **Automatic snapshots** follow the ZFS user property `byonas:snapshots`, for example
  `hourly=24,daily=14,weekly=8,monthly=12` (how many of each to keep). ZFS inherits it, so
  setting it on a pool covers every dataset in it; `off` stops it for a subtree. The timer
  `byonas-snapshots.timer` runs `byonasd -snapshot-run` every hour: it takes what is due, then
  removes the oldest automatic snapshots past the number to keep. Only snapshots named
  `byonas-<kind>-...` are ever removed. There is no database: `zfs get byonas:snapshots` shows
  the whole schedule.
- **Backups of other machines** go to restic's REST server as Debian ships it
  (`restic-rest-server` and `restic`, suggested packages). byonas sets `BACKUP_DIR` and the
  options in `/etc/default/restic-rest-server`: `--append-only` (a machine adds backups but
  cannot remove or change them), `--private-repos` (it reaches only its own) and TLS with a copy
  of byonas's certificate in `/etc/restic-rest-server/byonas`. Each machine gets an account in
  `/etc/restic-rest-server/users.htpasswd` (bcrypt) and a repository `BACKUP_DIR/<name>` with
  two keys: the machine's, shown once, and byonas's own in `/etc/byonas/backup` (mode 0600).
  With its key byonas reads the snapshots for the Backups page and the overview, and mails when
  a machine has not backed up for three days. The timer `byonas-backup.timer` runs
  `byonasd -backup-run` once a day: it keeps one backup per day for 7 days, per week for 5 weeks
  and per month for 12 months (`restic forget --prune`, which an append-only machine cannot run),
  and gives the server a renewed certificate. byonas runs restic as the server's own account, so
  every file in a repository stays the server's. A server set up by hand is shown, not changed.
- **byonas-agent** runs on the machines that back up (Linux for now; Windows and macOS follow).
  The .deb carries it for amd64 and arm64 in `/usr/share/byonas/agent`, and byonas-web serves it
  at `/agent/<file>`; the Backups page shows the commands with its SHA-256, a one-time pairing
  code (valid for an hour) and, for a self-signed certificate, the fingerprint the agent pins.
  `byonas-agent install` pairs: byonas-web makes the machine's account and repository and gives
  the agent a token (kept as a hash in `/var/lib/byonas/agents.json`, with the machine's
  settings). The agent then runs as the systemd service `byonas-agent` (root, Nice=19, idle I/O)
  with its config in `/etc/byonas-agent`. It checks in over HTTPS: it reports its last backup
  and the progress of a running one, and gets its settings back (folders, what to skip, every
  how many hours, an upload limit), which are set per machine on the Backups page. byonas-web
  holds a check-in for up to 25 seconds until it has something for the agent, and the agent
  checks in again at once, so "Back up now", "Stop" and the folder tree reach it within a
  second (an older agent checks in every minute). For the tree the agent lists the subfolders
  of the folder that is opened: names only. It runs `restic backup` when one is due, or at once
  after "Back up now", and only when it reaches the NAS; "Stop" interrupts restic, which keeps
  what it sent for the next backup. restic is the system's (`apt install restic`) or one next to
  the agent.
- **Getting files back**: "Restore" on the Backups page browses a machine's backups on the NAS
  with byonas's own key (`restic ls` and `restic dump`, read-only with `--no-lock`), so it works
  while the machine is off. A file downloads as it is, a folder as a zip file, streamed from
  restic through byonasd's socket to the browser. Restoring on the machine goes through its
  agent (`restic restore`), always into a new folder that must not exist yet, so nothing on the
  machine is overwritten; the folder gets the owner and permissions of the one it is in, and the
  Backups page shows the restore's progress and result.
- **Cloud sync** keeps folders on the NAS in step with Google Drive, Dropbox and OneDrive through
  Debian's `rclone` (a suggested package). The accounts are the remotes in
  `/etc/rclone/rclone.conf` (root only); one is added with the token that
  `rclone authorize "<provider>"` prints on a computer with a browser, through rclone's own OAuth
  app or one of your own. Each task is the systemd service `byonas-sync-<name>` with a timer of
  the same name, written from `/etc/byonas/cloudsync.json`: `rclone sync` to or from the cloud,
  or `rclone copy` both ways (nothing is deleted; Debian's rclone 1.60 has no dependable two-way
  sync with deletes). rclone logs JSON stats every 5 seconds; byonas reads them from the
  journal of the run for the progress and the totals on the Cloud sync page, and mails when a
  run fails. Other units in `/etc/systemd/system` that run rclone are shown as set up by hand:
  byonas starts them on request but does not change them.

## Building

Needs Go 1.27, a C compiler (byonasd loads libpam through cgo), Node 24 and dpkg-deb.

    make test     # go vet and go test
    make deb      # build/byonas_<version>_amd64.deb, web app included

For development, run `make dev-daemon` and `make dev-web` in two terminals and open
http://127.0.0.1:8090. byonasd then runs as you: reading pools works, changing them does not.

Anything that changes storage is tried in a VM, never on a real NAS:
`scripts/dev-vm.sh create` builds a Debian 13 VM with QEMU (no libvirt, no root), with a ZFS
pool `devpool` on four files and a pool `tank` on virtual disks: a mirror of two SATA disks with
an NVMe cache, plus an NVMe disk in no pool, all with SMART. `scripts/dev-vm.sh deploy`
installs the current build there. While the VM runs, its byonas-web is on
https://localhost:8091 (self-signed certificate); log in as `dev` after giving it a password
with `scripts/dev-vm.sh ssh sudo passwd dev`.

## License

Apache-2.0, see [LICENSE](LICENSE).

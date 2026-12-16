# How byonas works

The details behind the [README](../README.md), one part at a time: what byonas changes, where it
keeps it, and what it leaves alone.

## byonasd

byonasd runs as root and listens only on a unix socket (`/run/byonas/byonasd.sock`, mode 0660, group
`byonas`). It knows a fixed list of named actions, each with typed, validated arguments; anything
else is refused. Every call is logged with the uid that made it. It shares the system's mount
namespace (no PrivateTmp): a pool or dataset it creates is mounted for everyone.

What byonasd has to remember is in `/var/lib/byonasd`, which only root can enter. `/var/lib/byonas`
belongs to byonas-web, so byonasd writes nothing there and trusts nothing in it: the one thing it
reads is byonas-web's self-signed certificate, for the backup server, and only when it is one.

Every setting byonas saves goes to a temporary file beside it, is flushed to the disk and then takes the
place of the old one in one step, so a full disk or a power cut leaves the old file, not half a one.
What that looks like when a disk, the power or an update fails is in [failures.md](failures.md).

## byonas-web

byonas-web runs as the unprivileged user `byonas`, serves the Vue app and a small JSON API, and asks
byonasd for everything that needs root. It serves HTTPS on port 8443: with your own certificate (set
in `/etc/default/byonas-web`, renewals are picked up by themselves), with one from Let's Encrypt
that byonasd gets and renews (a DNS-01 challenge through the ClouDNS API, so the NAS need not be
reachable from the internet), or else with a self-signed one it makes. Passkeys need a certificate
the browser trusts. The Let's Encrypt certificate is served for its own name; whoever comes by an
address or another name gets the self-signed one, which the backup agents may have pinned. The
self-signed certificate lasts two years and is made again 30 days before it ends, with the same key.

## Login

Login uses the Linux account of a member of the `sudo` group (`byonasd -admin-group` to change it).
byonasd checks the password through PAM (`/etc/pam.d/byonas`), so account locks and expiry apply as
for any login. Sessions survive a restart of byonas-web: `/var/lib/byonas/sessions.json` keeps them,
as hashes of the tokens only. After a password login you can add passkeys (Passkeys tab), on an
address the certificate covers or on localhost. Every passkey login asks byonasd again whether the
account may log in, so locking or expiring the Linux account, or taking it out of the group, stops
its passkeys too, and so does every open session: byonas-web asks again every 5 minutes. A login is
root on the NAS: an app's compose file alone can give that. byonasd checks what it is asked, so a bug in byonas-web is not root by itself, but a
stolen login is. Treat it as the root password and keep the panel off the internet. Failed logins
are throttled per address, per /64 for IPv6.

## Pools

Pools are made and grown only on free disks: no pool (also not an exported one), array, file system,
mount or swap on the disk or its partitions, checked again by byonasd just before `zpool` runs.
Disks go to `zpool` by their `/dev/disk/by-id` name, with `-f` (an old, unused partition table is
erased) and `ashift=12`. A pool grows in the ways its layout allows: another mirror pair, a disk
attached to a mirror or a single disk, RAID-Z expansion (OpenZFS 2.3) or another RAID-Z group, and
cache, log or spare devices. A disk that only holds leftovers (a pool that is not imported, a file
system nobody mounts, unused partitions) can be erased on the Disks tab, after typing its name:
`zpool labelclear` for the ZFS labels, then `wipefs --all` on each partition and on the disk. byonas
refuses a disk in use (also an LVM volume or unlocked LUKS device nothing mounts) or one that
`/etc/fstab` or `/etc/crypttab` names. Only signatures are wiped, not the data blocks. Every part of
these forms, and of the dataset, app, share and mail forms, explains itself in one panel beside the
form while you are in it (on a narrow screen: under it, after its ?); for a choice, that is what the
chosen option is good and bad at, and what the others are.

## Apps

Apps are Docker Compose stacks, one folder per app in `/opt/stacks` with its compose file, the
layout Dockge uses: a machine that ran Dockge needs no migration, and byonas adds no files of its
own. What runs is read from the Docker socket; start, stop, restart, update (pull, then up) and
remove go through `docker compose` in the background, and the app shows how the last one went. An
edited compose file is saved only after `docker compose config` accepts it. A compose file is edited
as text or in a form, as the user prefers: per service the image, restart policy, ports, folders,
environment and graphics chips. The form writes into the same YAML document (with the `yaml` library), so comments and
settings it does not show stay as they were. Editing a compose file is root on the NAS, as it is for
anyone in the docker group: that is why only the admin group can log in. The editor and the Apps
page say which settings reach beyond the app's own containers: privileged, the Docker socket, system
folders or `/`, `pid: host`, capabilities such as `SYS_ADMIN` and an unconfined seccomp or AppArmor
profile can take over the NAS; `network_mode: host`, devices (other than a graphics chip) and other capabilities beyond the ones Docker gives every
container are noted. Per container byonas shows
the image's version (its OCI label, else `<NAME>_VERSION` in its environment, else the tag), the
addresses Traefik or caddy-docker-proxy serve it on (from its labels), memory and CPU (from its
cgroup, as `docker stats` counts them) and whether the registry has a newer image: byonasd asks
Docker (`GET /distribution/<image>/json`, with Docker's own registry logins) for the digest the
image name points to, every 6 hours while someone looks at the apps or on "Check for updates", and
compares it with the image the container runs. Nothing is pulled until Update is pressed.

## Nextcloud

Nextcloud has a tab of its own under Cloud, next to Sync, rather than a row among the apps.
"Add Nextcloud" there asks three things: the dataset its files go in, its name and port,
and its first admin. byonasd then makes the dataset `nextcloud` in it, with `html` (the program
files), `data` (everyone's files) and `db` (MariaDB, record size 16K), owned by the image's
www-data where Nextcloud writes. When the dataset has no snapshot schedule, `nextcloud` gets one
(hourly for a day, daily for two weeks, weekly for two months, monthly for half a year).

It writes a plain compose stack to `/opt/stacks/nextcloud`: the official `nextcloud` image pinned
to a major version (Nextcloud goes up one major at a time), MariaDB, Redis, a container for the
background jobs (`/cron.sh`) and Caddy for HTTPS. No Nextcloud AIO: that manages itself through the
Docker socket, outside its compose file. Port 443 is byonas's, so Caddy listens on a port of its own
(8443 unless that is taken); to reach Nextcloud from outside, forward 443 on the router to that port,
which opens Nextcloud and never the panel. The passwords of the database and Redis are random, in
`.env` (root only). The admin password goes to the image as a compose secret, and byonasd empties
that file as soon as `config.php` says Nextcloud has installed itself. A hook the image runs after
its install switches background jobs to cron, sets the maintenance window to the night and turns on
External storage.

The certificate is in `certs/`. It starts self-signed; when Let's Encrypt is set up for the NAS,
byonasd asks for one for Nextcloud's name too, with the same account and DNS provider, renews it 30
days before it ends, and restarts the proxy (only when it runs) to load it. A name Let's Encrypt
cannot certify, such as `cloud.lan`, keeps the self-signed one. After the install it is an app like
any other: byonas keeps the certificate going, guards its updates and changes nothing else.

Before every update of the stack, the Update button's or a step to a new major version, byonasd dumps
the database with `mariadb-dump` in the db container to `dumps/` in the `nextcloud` dataset (root
only), then takes the snapshot `byonas-update-<time>` of `nextcloud` and the datasets in it. The
last 3 dumps and update snapshots stay. When the dump fails the update does not start; a stopped
database gets no dump, the snapshot still. A dump is what brings the database back on another
MariaDB version, the snapshot brings back everything as it was. The image is pinned to a major
version, so an update pulls the newest release within it. When the next major is on Docker Hub
(byonasd asks at most every 6 hours) the Nextcloud tab offers the step to it: after the dump and the
snapshot byonasd writes the new tag into the compose file for the nextcloud and cron containers,
and the image upgrades Nextcloud as it starts. One major at a time, as Nextcloud requires.

The Nextcloud tab and the overview show what `occ status` says (checked at most once a minute): the
version, maintenance mode, a database upgrade that did not finish, and when the background jobs last
ran. Maintenance mode, a pending upgrade and background jobs that stayed away more than an hour are
notes on the overview; a Nextcloud you stopped yourself is not.

NAS folders (a share, a dataset) show in Nextcloud as External storage of the type Local. byonasd
adds the folder as a volume (`/nas/<name>`) to the nextcloud and cron containers, lets them join the
folder's group (`group_add`; Apache and cron drop to www-data with the groups of the container's
`/etc/group`, so a start script in the stack, `byonas/join-groups.sh`, puts www-data in those
groups before the image's own entrypoint runs), registers the mount with
`occ files_external:create` (for everyone, or for Nextcloud's admin group only) and recreates the
two containers. byonas changes no
permissions: Nextcloud may write where the folder's group may write and only reads the rest, and the
dialog says which. Root's group is never joined, and system folders and the folders that hold
Nextcloud's own files are refused. Files changed over SMB or NFS show in Nextcloud the next time the
folder is opened. Nextcloud writes files 664 and folders 775 (`localstorage.umask`), owned by
www-data; with the setgid bit on the folder they get its group. The compose file says which folders
are mounted, Nextcloud's own list how each shows.

## NFS shares

NFS shares live in `/etc/exports`, as without byonas. byonas changes only the line of the share you
change; comments, and lines it would not write back as they are (continued over several lines, a
comment after them, options it does not know), stay untouched and are shown as such. Shares in
`/etc/exports.d` (where `zfs share` writes those of datasets with `sharenfs`) are shown, never
changed. After a change `exportfs -ra` loads the file; when it refuses, the old file goes back.
System folders (`/etc`, `/root`, `/usr`, ...) cannot be shared. The NFS server itself is
`nfs-kernel-server`, a suggested package: install it to share.

## SMB shares

SMB shares live in `/etc/samba/smb.conf`, as without byonas. byonas changes only the section of the
share you change, and only sections it understands completely (path, comment, valid users, read
only, browseable, and the group and Time Machine settings below, no comments inside); `[global]`,
`[homes]`, printers and sections with other settings are shown and left alone. Before a change goes
in, `testparm` checks the new file; then smbd reads it again. Samba keeps its own passwords: byonas
sets or removes them (`smbpasswd`) for regular accounts (uid 1000 and up). People who only use the
shares, such as housemates, get an account on Shares > Accounts: a Linux account that cannot log in
(`adduser --disabled-login`, no home folder) with a Samba password and groups. A share can give new
files to a group whose members may all change them (force group with create mask 0664 and directory
mask 0775), or take Time Machine backups from Macs (`vfs objects = catia fruit streams_xattr`,
`fruit:time machine`, an optional maximum size; needs `samba-vfs-modules`). Samba itself is `samba`;
both are suggested packages.

### Spotlight search

A share can have Spotlight search: the search field of the Finder on a Mac then asks the NAS, where
it otherwise goes through every folder over the network. Samba can do this when it has an
Elasticsearch server to ask. byonasd takes that part, without Elasticsearch: it answers the one
request Samba makes, on 127.0.0.1:29200 and only to Samba's own search process, from a list of names,
sizes, dates and kinds in an SQLite file (`/var/lib/byonasd/search.db`, 100 to 200 MB for a
million files). It does not look inside files, so a search for text in a document finds nothing.

byonasd goes through the shares once. After that the kernel tells it which names change (fanotify,
one watch per file system, also on ZFS), whoever changes them: Samba, NFS, an app. After a restart it
reads only folders in which something changed. A file system that sends no news, such as FUSE, is gone
through every 6 hours. Hidden files, what is inside a package that a Mac shows as one file
(`.photoslibrary`, `.sparsebundle`) and file systems of other machines are left out.

Samba looks at every file that is found as the account that searches, and leaves out what that
account cannot read. The share gets `spotlight = yes`, `spotlight backend = elasticsearch` and
`elasticsearch:address`, `port` and `max results`. Two settings can only be in `[global]`, the one
place where byonas adds lines there: `elasticsearch:ignore unknown attribute` and `ignore unknown
type`, without which a search fails on any property Samba does not know. They go again with the last
share that has the search on. Samba's search process reads `smb.conf` only when it starts, so after
such a change byonas ends it, and Samba starts a new one at the next search. Without such a share
byonasd keeps no list and listens on no port.

## Alerts

Alerts go by mail, the way Debian already sends them: zed (ZFS events, and scrub results), smartd
and mdadm mail root. byonas sets up msmtp (`msmtp-mta` and `bsd-mailx`, suggested packages) to
deliver that: the mail server and login go into the default account of `/etc/msmtprc` (mode 0600, as
it holds the password), and `/etc/aliases` sends mail for root, and for any other local user, to
your address. Only the settings the form shows are changed; other accounts, settings and comments
stay. When zed has no address, it gets root. Whether every finished scrub is mailed or only one with
problems is `ZED_NOTIFY_VERBOSE` in zed.rc. The Alerts tab sends a test mail the way the alerts go
(`msmtp root`), says which program mails what and why one does not, and lists the open alerts: what
the overview finds wrong now, so they close by themselves once fixed.

## System

System shows the apt updates (`apt-get -s dist-upgrade`, security fixes marked) and installs the
security ones or all of them. apt runs in a transient unit, `byonas-apt.service` (systemd-run), not
under byonasd: an upgrade that restarts byonasd must not take apt down with it. Its output goes to
`/var/lib/byonasd/apt.log`, which ends with apt's exit code, so the page follows the run and knows
how it ended. Before every install `dpkg --configure -a` finishes what an earlier run left half done.
A changed configuration file keeps your version, and needrestart only lists what to
restart. When a newer kernel is installed the page asks for a reboot, and refuses it while there is
no ZFS module for that kernel yet: the pools would not import. Automatic security updates are
unattended-upgrades, switched in `/etc/apt/apt.conf.d/20auto-upgrades`. The services a NAS depends
on, and every failed unit, are listed with their log; the safe ones can be started, restarted or
stopped (byonas itself and stopping ssh are not offered). What the power button does is set in a
logind drop-in of byonas's own.

byonas updates itself from its signed releases on GitHub. Once a day (System, Updates turns that
off; `/etc/byonas/updates.json`) byonasd downloads `SHA256SUMS` of the newest release with its
signature, and checks that with `sqv` against the release key, whose public half is built into
byonasd. Only then does it count which version the file names; a newer one shows on System, About
and the Overview. GitHub gets a plain download request, with nothing about the NAS in it. The
update button starts `byonas-apt.service` again: there `byonasd -fetch-update` downloads the package
to `/var/cache/byonas-update`, which only root can write, checks the signature and the checksum once
more, and apt installs it. Half way byonasd and byonas-web restart, the unit does not, and the page
loads itself again in the new version. A package that does not match stops there, with nothing
installed.

## Graphics

The Graphics tab under System takes each graphics chip from `/sys/class/drm` and, for a chip with no
driver yet, from the PCI bus (display controllers, class 03). For Intel, AMD and NVIDIA it checks
three things: whether the right kernel driver has the chip (i915 or xe, amdgpu, nvidia), whether
the kernel log of this boot says a firmware file could not be loaded for it, and which video
formats it decodes and encodes in hardware (`vainfo` on its render device; for NVIDIA's driver
`nvidia-smi`). Apps in containers bring their own video libraries, so what the host needs is above
all the kernel side: the driver and its firmware.

A chip that misses something gets one button for a fixed set of Debian packages:
`firmware-intel-graphics`, `intel-media-va-driver-non-free` and `vainfo` for Intel;
`firmware-amd-graphics`, `mesa-va-drivers` and `vainfo` for AMD; for NVIDIA the DKMS driver with its
GSP firmware, `nvidia-smi` and the CUDA, NVENC and NVDEC libraries, without the X server a NAS has
no use for. Some of these are in Debian's non-free and non-free-firmware sections. byonas adds
those to Debian's own sources of this release first (the deb822 `.sources` files and the one-line
`sources.list` alike), keeps the old file as `.byonas-bak`, and leaves other repositories alone.
After the install a restart loads the new driver and firmware; the tab says so. With Secure Boot
on, the NVIDIA module is signed with DKMS's own key, which has to be enrolled once with
`mokutil --import /var/lib/dkms/mok.pub` and the blue MokManager screen at the next restart, which waits
10 seconds for a key and then boots on without it.

An app gets a chip in its compose form, under Graphics. For Intel and AMD that writes the chip's
render node under `devices` (`/dev/dri/renderD128`) and the number of the group that may use it
under `group_add`: that number differs per machine (the `render` group), and an app that does not
run as root cannot open the chip without it. Taking the chip back removes both; other groups stay. A
whole `/dev/dri` in the file counts as having every chip, and a render node this NAS does not have
is pointed out, as Docker does not start an app with one.

An NVIDIA card is a reservation under `deploy`, with the `video` capability NVENC needs, by UUID
when there is more than one card; that needs NVIDIA's container toolkit, the one thing byonas
installs that Debian does not have. On a click in the Graphics tab byonasd adds NVIDIA's repository
as a source of its own (`byonas-nvidia-container-toolkit.sources`, with NVIDIA's key in it, so the
key signs nothing else) and a pin that lets apt take the toolkit's four packages from there and
nothing more; a source for it that is already there is used as it is. Docker looks for the toolkit
when it starts, so it is restarted after the install, and the containers that ran are started again.
The form leaves `gpus:` and `runtime: nvidia` to the text. The Graphics tab names the apps that have
each chip, from their compose files.

## Network

Network changes go into the files of the stack the machine already uses (systemd-networkd, netplan
or ifupdown): addresses, gateway, DNS and bonds. Every change goes in with a rollback armed: unless
the browser confirms it within two minutes, the old files come back, so a mistake cannot lock you
out. WireGuard and OpenVPN clients are set up the Debian way (`wg-quick@` and `openvpn-client@`, a
file per tunnel), with the same rollback for turning one on or off; OpenVPN options that would run
programs on the NAS, or read and write files on it (`tls-export-cert`, a proxy password from a file),
are refused.

From outside, phones and laptops come in on the NAS's own WireGuard server: the interface
`byonas-vpn`, brought up by `wg-quick@byonas-vpn`. It is set up in `/etc/byonas/vpn-server.json`, and
byonas makes `/etc/wireguard/byonas-vpn.conf` from that; both are readable by root only. The VPN gets
a random /24 between 10.64.0.0 and 10.191.255.0, so that it seldom meets the network of a hotel, and
the NAS is its first address. Each device has keys of its own. Its private key is made on the NAS,
shown once as a QR code or a file, and not kept: a device that lost it gets a new one. Adding or
removing a device does not disturb the others, and a removed one is out at once.

What a device reaches is enforced on the NAS, in an iptables chain `BYONAS-VPN`, whatever the device
has in its own file: only the NAS (with the ports its apps publish), or also the networks you name.
For those the NAS forwards the traffic and stands in for the device, so the machines at home need no
route back. Turning the VPN off takes the rules away. The router has to send the UDP port on to the
NAS; byonas does not change the router, and a firewall you set up on the NAS yourself has to let that
port in.

The name of the house can follow its internet address (dynamic DNS), with the DNS provider's API that
the certificate uses, ClouDNS. Every five minutes byonasd asks that API which address the NAS comes
from, over the home network's own interface, so the address of a VPN the NAS is in does not count. Only
when it is another one does it change the A record of the name, to a lifetime of five minutes; once a day
it reads the record back. No other service on the internet is asked, and the router takes no part. A
name that is a CNAME or has several A records is refused, and one that leads somewhere else only goes
over after a question. Only IPv4: the page warns when the name has an AAAA record too. The name and
the last address are in `/etc/byonas/dyndns.json`; when it fails for a day, the overview says so.

A machine with byonas-agent makes its own key and sends only the public one with its check-ins, once
it is allowed on the VPN page; the answer has the rest, so a change of the settings reaches it too.
Every minute, and within seconds after a change of network, the agent looks whether the NAS answers
directly: a TLS handshake with byonas-web at the NAS's home address, over each network interface by
itself, with the certificate it already trusts. If not, it asks the WireGuard server for a session
from its own process, without touching the machine's network, and only when that answers the tunnel
comes up: `byonas-home`, made by NetworkManager on Linux (a connection in `/run`, gone after a
restart) and by WireGuard for Windows on Windows. When the NAS stops answering through the tunnel,
it goes down again, so a VPN that does not work never takes the DNS with it. While it is on, the agent
reaches byonas-web at the NAS's address in the VPN, whatever its name leads to outside.

## Automatic snapshots

Automatic snapshots follow the ZFS user property `byonas:snapshots`, for example
`hourly=24,daily=14,weekly=8,monthly=12` (how many of each to keep). ZFS inherits it, so setting it
on a pool covers every dataset in it; `off` stops it for a subtree. The timer
`byonas-snapshots.timer` runs `byonasd -snapshot-run` every hour: it takes what is due, then removes
the oldest automatic snapshots past the number to keep. Only snapshots named `byonas-<kind>-...` are
ever removed. There is no database: `zfs get byonas:snapshots` shows the whole schedule.

## Backups of other machines

Backups of other machines go to restic's REST server as Debian ships it (`restic-rest-server` and
`restic`, suggested packages). byonas sets `BACKUP_DIR` and the options in
`/etc/default/restic-rest-server`: `--append-only` (a machine adds backups but cannot remove or
change them), `--private-repos` (it reaches only its own) and TLS with a copy of byonas's
certificate in `/etc/restic-rest-server/byonas`. Each machine gets an account in
`/etc/restic-rest-server/users.htpasswd` (bcrypt) and a repository `BACKUP_DIR/<name>` with two
keys: the machine's, shown once, and byonas's own in `/etc/byonas/backup` (mode 0600). With its key
byonas reads the snapshots for the Backups page and the overview, and mails when a machine has not
backed up for three days. The timer `byonas-backup.timer` runs `byonasd -backup-run` once a day: it
keeps one backup per day for 7 days, per week for 5 weeks and per month for 12 months (`restic
forget --prune`, which an append-only machine cannot run), and gives the server a renewed
certificate. byonas runs restic as the server's own account, so every file in a repository stays the
server's. A server set up by hand is shown, not changed.

## byonas-agent

byonas-agent runs on the machines that back up: Linux and Windows (macOS follows). The .deb carries
it for Linux amd64 and arm64 and Windows amd64 in `/usr/share/byonas/agent`, and byonas-web serves it at
`/agent/<file>`; the Backups page shows the commands with its SHA-256, a one-time pairing code
(valid for an hour) and, for a self-signed certificate, the fingerprint the agent pins. The agent
pins the key too, and every check-in tells it the current fingerprint and key and the backup
server's certificate for restic (or, once that one is from Let's Encrypt, the name to use), so a
renewed certificate or a move to Let's Encrypt needs no new pairing.
`byonas-agent install` pairs: byonas-web makes the machine's account and repository and gives the
agent a token (kept as a hash in `/var/lib/byonas/agents.json`, with the machine's settings). With a
new code it also pairs a machine that was paired before, such as one you removed from the Backups page:
once the code worked, the new pairing takes the place of the old one, whose config stays beside it as
`agent.json.old`. Without a code it only installs the agent and keeps the pairing. The
agent then runs as the systemd service `byonas-agent` (root, Nice=19, idle I/O) with its config in
`/etc/byonas-agent`. It checks in over HTTPS: it reports its last backup and the progress of a
running one, and gets its settings back (folders, what to skip, every how many hours, an upload
limit), which are set per machine on the Backups page. byonas-web holds a check-in for up to 25
seconds until it has something for the agent, and the agent checks in again at once, so "Back up
now", "Stop" and the folder tree reach it within a second (an older agent checks in every minute).
For the tree the agent lists the subfolders of the folder that is opened: names only. It runs
`restic backup` when one is due, or at once after "Back up now", and only when it reaches the NAS;
"Stop" interrupts restic, which keeps what it sent for the next backup. restic is the system's (`apt
install restic`) or one next to the agent. On Windows the agent is the service `byonas-agent`
(LocalSystem, below normal priority) in `Program Files\byonas-agent`, with its config in
`ProgramData\byonas-agent` for SYSTEM and the Administrators only; it fetches its own restic, and
backs up from a shadow copy (VSS), so open files are read as they were at one moment.

The service writes how it goes to `status.json` (`/run/byonas-agent` on Linux,
`ProgramData\byonas-agent\status` on Windows) every two seconds when something changed and at
least every minute: whether it reaches byonas, the backup that runs and the last one, a restore,
and every synced folder. Every user on the machine may read it, so it holds no passwords and no
names of the files being backed up. `byonas-agent status` prints it for anyone (`-json` as it is);
a file older than three minutes means the service does not run. `byonas-agent tray` is the icon in
the notification area of the person at the machine, started at login (`/etc/xdg/autostart` on
Linux, the Run key of the machine on Windows, both written by the service): its colour is the
worst of the status (green, blue while busy, grey away from home, amber when something waits,
red when something failed). A click opens its menu, which says it line by line, with the next
backup, the NAS it talks to and the agent's version below; only "Open the Backups page" goes to
byonas. The one thing it can change is the switch of the VPN: it asks the service for that over a
socket (`/run/byonas-agent/control.sock`, the pipe `byonas-agent` on Windows) that everyone at the
machine may use and that takes nothing else. It notifies when a backup fails, a restore ends, deletes wait to be allowed, both sides
changed a file, a sync keeps failing or the service is gone. On Windows the tray is `byonas-agent-tray.exe`, a copy of the agent the service
makes with its header marked as a windowed program, so no console window opens; when the agent
updates itself, the tray sees the new version in `status.json` and starts the new copy.

## Getting files back

"Restore" on the Backups page browses a machine's backups on the NAS with byonas's own key (`restic
ls` and `restic dump`, read-only with `--no-lock`), so it works while the machine is off. A file
downloads as it is, a folder as a zip file, streamed from restic through byonasd's socket to the
browser. Restoring on the machine goes through its agent (`restic restore`), always into a new
folder that must not exist yet, so nothing on the machine is overwritten; the folder gets the owner
and permissions of the one it is in, and the Backups page shows the restore's progress and result.

## Off-site copy

The off-site copy keeps a copy of the NAS itself somewhere else, for when the NAS is lost: a fire,
a theft, a pool that fails. restic (`restic`, a suggested package) copies the datasets you choose,
encrypted, to an SFTP server (a Hetzner Storage Box, a NAS at a friend's, any server with SSH) or
to a cloud sync account through rclone. For SFTP the NAS logs in with an SSH key of its own in
`/etc/byonas/offsite` and trusts the server's key as it first sees it. The repository password is
made by byonas and kept there too (mode 0600); the recovery sheet on the Backups page gives it to
you with the commands to get the files back without byonas, because a copy that only the lost NAS
could open is no copy. Setting up on a new NAS with the old place and password goes on with the
copy made before. `byonas-offsite.timer` starts `byonas-offsite.service` every day at the time set
(`byonas-offsite.timer.d/byonas.conf`), which runs `byonasd -offsite-run`: it takes a snapshot
`byonas-offsite` of every chosen dataset at the same moment and mounts each one read-only over the
dataset's own folder, in the service's own mount namespace (`PrivateMounts=yes`), so restic reads
a consistent copy under the real paths while everything else on the NAS keeps seeing the live
files. Then it runs `restic backup`, `restic forget` (7 daily, 5 weekly and 12 monthly copies) and
once a week `--prune`, and removes the snapshots again. The Backups page shows the progress and the
last copy; the overview and a mail say when the last good copy is more than three days old.

## Cloud sync

Cloud sync keeps folders on the NAS in step with Google Drive, Dropbox and OneDrive through Debian's
`rclone` (a suggested package). The accounts are the remotes in `/etc/rclone/rclone.conf` (root
only); one is added with the token that `rclone authorize "<provider>"` prints on a computer with a
browser, through rclone's own OAuth app or one of your own. Each task is the systemd service
`byonas-sync-<name>` with a timer of the same name, written from `/etc/byonas/cloudsync.json`:
`rclone sync` to or from the cloud, or `rclone copy` both ways (nothing is deleted; Debian's rclone
1.60 has no dependable two-way sync with deletes). rclone logs JSON stats every 5 seconds; byonas
reads them from the journal of the run for the progress and the totals under Cloud, Sync, and
mails when a run fails. Other units in `/etc/systemd/system` that run rclone are shown as set up by
hand: byonas starts them on request but does not change them.

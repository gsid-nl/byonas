# byonas plan

Agreed on 2026-12-11. byonas is a control panel for a NAS on plain Debian 13. It replaces
Cockpit plus Dockge on the GSID home NAS, which moved from TrueNAS to Debian on 2026-12-10, and
it is built in the open with a blog series on gsid.nl.

## Goal

A NAS has one job: keep data safe and available. byonas exists to make a self-built NAS as good as
it can be at that job and to make running it something you keep up with: health, failing disks,
scrub results, snapshots and updates visible in one place, and warnings that reach you. Every
feature is weighed against that job first; the first screen answers "is my data safe?".

## Principles

- **Debian stays Debian.** byonas manages what is there and keeps state in the normal places:
  ZFS properties, `/etc/exports`, compose files in `/opt/stacks`, systemd timers. No private
  database that becomes the source of truth. Removing byonas leaves a working system.
- **Small trusted core.** Everything that needs root goes through one small daemon with a fixed
  list of actions. The web side never runs as root and never builds shell commands.
- **One package.** A single `.deb` with two binaries and the frontend embedded. No PHP, no Node
  and no separate web server on the NAS.
- **ZFS is recommended, not required.** byonas runs on any Debian storage layout. ZFS is the
  layout it manages; without it, byonas still watches what is there.

## v1 scope

| Area | What v1 does |
|---|---|
| Overview | CPU, memory, temperatures, pool, array and filesystem health, disk health, running apps, open alerts |
| Storage | ZFS: pools (status, capacity, scrub), datasets (create, quota, key properties), snapshots (list, create, delete, schedule). Without ZFS: mdadm arrays and filesystems, read-only |
| Disks | SMART status and test results per disk, which pool and vdev a disk belongs to |
| Apps | Compose stacks in `/opt/stacks`: list, start, stop, pull and update, logs, edit compose |
| Shares | NFS exports, SMB shares (Samba) with the Samba passwords of existing accounts |
| System | systemd services, apt updates, network overview |
| Alerts | Mail through msmtp for ZFS events (zed), SMART (smartd) and scrub results |
| Login | Linux account password (PAM) and passkeys |

Not in v1: an installer or own distribution, VMs, multiple NAS hosts, OS release upgrades. SMB was on
this list; it went into v1 on 2026-12-11, without creating Linux accounts.

## Storage without ZFS

Decided on 2026-12-11. Plenty of Debian NAS machines run mdadm with ext4 or xfs, or btrfs, and ZFS
on Debian means DKMS from contrib, which is reason enough for some people to skip it. So:

- Without ZFS, byonas shows mdadm arrays (from `/proc/mdstat`) and the data filesystems (ext4,
  xfs, btrfs, f2fs; from `/proc/self/mountinfo` and `statfs`), with the same 80% fullness rule
  as pools.
- A missing ZFS is a note on the overview, saying what is missing (checksums that catch silent
  corruption, snapshots), not something that needs attention. A degraded or inactive array, or
  a nearly full filesystem, does need attention.
- Managing pools, datasets and snapshots stays ZFS-only in v1. btrfs management comes later if
  people ask for it.

## Backups of other machines, and cloud sync

Decided on 2026-12-13, on top of the v1 table. A NAS also keeps the data of the other machines in
the house safe, so byonas manages both ends from its own UI: a backup target on the NAS and a
small agent on each machine.

- **Engine: restic.** restic and restic-rest-server are in Debian 13 (main), Kopia is not. With
  byonas' own UI, Kopia's desktop app is no longer a reason to pick it. Borg has no Windows client.
- **NAS side**: restic-rest-server as Debian ships it, configured in
  `/etc/default/restic-rest-server` and `/etc/restic-rest-server/users.htpasswd`, with
  `--append-only`, `--private-repos` and TLS from the byonas certificate. One account and one
  repository per machine, in a dataset the user picks. The machine has its own repository key;
  byonas holds a second one, so it can read the snapshots for the overview, run the retention
  (forget and prune, which an append-only client cannot) and serve restores.
- **Agent**: byonas-agent in Go, as a Windows service, a launchd job and a systemd unit. It
  connects out to byonas, is paired with a one-time code, ships its own restic binary, runs
  backups at low priority and only knows a fixed list of actions. The byonas UI offers the
  installer, with the NAS address and the code already in it. It updates itself (2026-12-15):
  when byonas serves a newer agent for its system and processor, the agent fetches it over the
  pinned connection, checks size, sha256 and its version command, renames it into place and
  starts it in the same process; never while a backup or restore runs. Not on Windows yet.
- **Restore**: browsing and downloading files on the NAS; restoring a folder through the agent,
  into a separate folder unless asked otherwise.
  First step (2026-12-14): browsing, downloads (a folder as zip) and restoring through the agent
  into a new folder. Restoring over the original and the periodic restore test come later.
- **Reporting**: one row per machine (green, orange, red) with the last backup, its size and what
  changed; one mail when a backup is late and one when it runs again; the date of the last
  restore test.
- **Off-site copy of the NAS itself**: snapshots and the machines' backups are lost with the
  NAS. Decided 2026-12-14: both restic and zfs send/receive, restic first. restic copies the
  chosen datasets, encrypted, to an SFTP server or a cloud sync account, from a ZFS snapshot
  mounted over each dataset's folder in the run's own mount namespace; the recovery sheet gives
  the password to the person. First step (2026-12-14): setup, daily timer, retention, stop, the
  status on the Backups page, a note on the overview and a mail after three days without a
  copy. Restoring from it in the browser and zfs send/receive to a second ZFS machine or a USB
  pool come later.
- **Cloud sync** (Google Drive, Dropbox, OneDrive) runs on the NAS, not in the agent, near real
  time through file watching and the providers' change feeds. Linux machines get Google Drive
  through the NAS, with the agent keeping a folder in sync with the NAS (later). Debian's rclone
  (1.60) is too old for a dependable two-way sync. Full Drive access needs Google's verification
  of the byonas OAuth app.
  First step (2026-12-13): the Cloud sync page with accounts (the remotes in rclone.conf, logged
  in with the token of `rclone authorize`), tasks as systemd timers (every 5 minutes at the
  most often, up, down, or both ways without deletes), progress from rclone's JSON stats, and a
  mail when a run fails. Near real time through file watching comes after that.
- **Folder sync between a machine and the NAS**: decided 2026-12-14, a sync of byonas's own in
  byonas-agent (not Syncthing, not rclone bisync). The agent drives it. Each round it compares
  the folder on the machine, the folder on the NAS and the archive (both sides as they were
  after the last round, each with its own sizes and times) path by path:
  - changed on one side: copied to the other; deleted on one side and unchanged on the other:
    deleted there too, into a trash (`.byonas-trash` on the NAS, the agent's own on the
    machine), kept 30 days;
  - a change wins over a delete; changed on both sides: the same content (sha256) is fine,
    else both are kept: the machine's version becomes `name (conflict HOST date time).ext`;
  - the first round brings both sides together and deletes nothing;
  - a round that would delete more than half of what was synced (from 50 paths up) or more
    than 1000 stops and asks in byonas first: an emptied or unmounted folder looks like that.

  Files go whole, to a temporary name next to the target, checked (size and sha256) before
  the rename. Near real time: inotify on the machine; on the NAS a watcher wakes the agent
  through its held check-in; a full rescan every hour as a safety net. On the NAS byonas-web
  serves the HTTPS and byonasd does every file operation in the synced folder (path checks,
  new files owned like the folder), handing open files to byonas-web over its socket so the
  data never passes through JSON. v1: Linux machines, regular files and folders (symbolic
  links are skipped). Steps: the plan of a round (`internal/foldersync`, done 2026-12-14),
  the NAS side (done 2026-12-14), the agent's rounds with trash and archive (done 2026-12-14:
  a round a minute, the archive in `/var/lib/byonas-agent`, a large delete waits for "Allow"
  in byonas, a NAS that cannot be reached stops the round), the watchers (done 2026-12-14:
  inotify on both sides, changes settle for 2 s (at most 10 s) before a round; byonasd
  streams NAS changes to byonas-web over `foldersync.watch`, which wakes the held check-in; a
  full round every hour, every minute when either side cannot be watched), the page (done
  2026-12-14: a Folder sync card on Backups).

## Architecture

- **byonasd**: runs as root, listens on a unix socket only, JSON requests. Every action is a
  named function with validated arguments (pool and dataset names checked against what exists).
  Reads come from `zpool`/`zfs -Hp`, `/proc/mdstat`, `/proc/self/mountinfo`, `smartctl --json`,
  `lsblk --json`, the Docker socket and systemd over D-Bus.
- **byonas-web**: runs as user `byonas`, serves HTTPS and the embedded Vue app, handles login and
  sessions, and asks byonasd for everything privileged.
- **Frontend**: Vue 3 with Vite, Tailwind CSS v4 and shadcn-vue, the same stack as ezinvoice. The
  pages move over one by one; until then the old stylesheet sits in its own cascade layer under
  the Tailwind utilities.
- **Packaging**: `.deb` with systemd units for both, built in Gitea Actions.

## Development

- A Debian 13 VM with small ZFS pools on files and on virtual SATA and NVMe disks (with SMART), so
  destructive actions never touch real data.
- The GSID home NAS is the first real install, after the VM.

## Blog

Every step that is worth reading about gets a post on gsid.nl/en/blog (in English). Drafts live in
[docs/blog](blog/README.md).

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

## v1 scope

| Area | What v1 does |
|---|---|
| Overview | CPU, memory, temperatures, pool health, disk health, running apps, open alerts |
| Storage | Pools (status, capacity, scrub), datasets (create, quota, key properties), snapshots (list, create, delete, schedule) |
| Disks | SMART status and test results per disk, which pool and vdev a disk belongs to |
| Apps | Compose stacks in `/opt/stacks`: list, start, stop, pull and update, logs, edit compose |
| Shares | NFS exports |
| System | systemd services, apt updates, network overview |
| Alerts | Mail through msmtp for ZFS events (zed), SMART (smartd) and scrub results |
| Login | Linux account password (PAM) and passkeys |

Not in v1: an installer or own distribution, VMs, SMB, multiple NAS hosts, OS release upgrades.

## Architecture

- **byonasd**: runs as root, listens on a unix socket only, JSON requests. Every action is a
  named function with validated arguments (pool and dataset names checked against what exists).
  Reads come from `zpool`/`zfs -Hp`, `smartctl --json`, `lsblk --json`, the Docker socket and
  systemd over D-Bus.
- **byonas-web**: runs as user `byonas`, serves HTTPS and the embedded Vue app, handles login and
  sessions, and asks byonasd for everything privileged.
- **Frontend**: Vue 3 with Vite, the same stack as Misiv.
- **Packaging**: `.deb` with systemd units for both, built in Gitea Actions.

## Development

- A Debian 13 VM with a small ZFS pool on files, so destructive actions never touch real data.
- The GSID home NAS is the first real install, after the VM.

## Blog

Every step that is worth reading about gets a post on gsid.nl/en/blog (in English). Drafts live in
[docs/blog](blog/README.md).

Notes (not published): first post of the series. Short on the TrueNAS switch (Guido 2026-12-11: less
about what was and what was tried, more about the development). Sources: docs/plan.md. First person
singular, English. Opens with what a NAS is for (Guido 2026-12-11). About 1100 words.

---

# Build Your Own NAS: a control panel for plain Debian

A NAS has one job: keep your data safe, and keep it available. Photos, documents, the backups of your other machines, your media library: they live in one place, on disks that are watched, checked and copied, and every device in the house can reach them. Everything else a NAS does, from streaming your videos and browsing your photo library to running a DNS server, builds on that one job. If the storage can't be trusted, nothing on top of it can.

Doing that job well takes two things. The first is building it right: decent disks, ZFS with redundancy, snapshots and scrubs. The second is the part that usually goes wrong: running it. Noticing that a disk is starting to fail before it actually does. Seeing that last night's scrub found errors. Knowing that snapshots really are being taken, and that the updates are done. In my experience, a NAS loses data far more often because nobody saw the warning signs than because the hardware was bad.

That is what **byonas**, short for Build Your Own NAS, is for: making a NAS you build yourself as good as it can be at its job, and making running it something you can actually keep up with.

## Why I'm building it

My NAS at home ran TrueNAS for years. It worked, but it felt more and more like an appliance you work around rather than a computer you run. So I moved it to plain Debian 13: ZFS pools, ordinary compose files and systemd timers, all in the places Debian expects them. What that didn't give me is a good way to look after it. Cockpit runs, but it is very basic, and pools, disks, apps and shares end up spread over separate plugins and tools. Nothing tells me in one place whether my data is safe. So I'm building that myself.

## What byonas is

A web control panel you install as a package on a Debian machine you set up yourself, on hardware you chose. It starts from the job: the first screen answers "is my data safe?", with pool health, disk health, the last scrub, the last snapshot and anything that needs attention. Then it covers what I actually use a NAS for:

- **Storage:** pools with their health, capacity and scrubs; datasets with quotas and the properties that matter; snapshots, by hand and on a schedule.
- **Disks:** SMART status and test results, and which pool and vdev each disk belongs to, so a failing disk is a name and a slot, not a guess.
- **Alerts:** mail when ZFS, SMART or a scrub has something to say, so a warning reaches you instead of waiting in a log.
- **Shares:** NFS exports, so the data is where your devices need it.
- **Apps:** Docker Compose stacks: start, stop, update, logs, edit the compose file.
- **System:** services, apt updates, a network overview.

## What it deliberately isn't

byonas is not a distribution and has no installer. Debian stays Debian. byonas keeps no database of its own that becomes the truth about your system: the truth stays where it already is. ZFS settings are ZFS properties, shares live in /etc/exports, apps are compose files in /opt/stacks, schedules are systemd timers.

That has one consequence I care about a lot: remove byonas and you still have a normal Debian machine, with normal pools and normal compose files that you can manage by hand. Nothing is locked in.

## The design

A control panel for a NAS needs root for almost everything it does, and it is a web application, which is exactly the kind of thing you don't want running as root. So byonas is split in two:

1. **byonasd** runs as root and listens on a unix socket only, never on the network. It knows a fixed list of actions, such as "create a snapshot of this dataset" or "restart this stack". Every action is a named function with checked arguments: a pool or dataset name has to exist before anything happens, and nothing is ever pasted into a shell command.
2. **byonas-web** runs as its own unprivileged user. It serves the web interface over HTTPS, handles logins (your Linux password, and passkeys) and asks byonasd for everything that needs privileges.

If the web side ever has a bug, the damage is limited to that short list of actions, instead of whatever root can do.

To read the state of the machine, byonas uses the tools Debian already ships, in their machine-readable modes. ZFS has a scripting mode that drops the headers and prints exact numbers, separated by tabs:

```bash
zpool list -Hp -o name,size,alloc,free,health
zfs list -Hp -t snapshot -o name,used,creation
```

Disks come from smartctl and lsblk, which both speak JSON, apps from the Docker socket, and services from systemd over D-Bus. No screen scraping, no guessing.

Both parts are written in Go, with the interface in Vue 3. Go gives me a single binary per process with the web interface built into it, so the whole thing ships as one .deb: no PHP, no Node and no separate web server on the NAS.

## How I'm building it

A panel that is meant to keep data safe must never be the thing that loses it, and the scariest bugs in a NAS panel are the ones that delete things. So I don't develop against real disks: I use a Debian 13 virtual machine with a small ZFS pool made of plain files. It behaves like the real thing, and a mistake in "delete snapshot" costs me a few gigabytes of sparse files.

```bash
truncate -s 2G /var/tmp/disk1.img /var/tmp/disk2.img /var/tmp/disk3.img /var/tmp/disk4.img
zpool create devpool raidz1 /var/tmp/disk1.img /var/tmp/disk2.img /var/tmp/disk3.img /var/tmp/disk4.img
```

My own NAS is the first real install, once the panel can be trusted with it. byonas is open source under the Apache 2.0 license; the code goes public as soon as there is something you can install.

## Next

The next post is about the skeleton: the daemon, how the web side talks to it over the socket, and the first screen, an overview of the pools. I'll write about every step here, including the ones that go wrong.

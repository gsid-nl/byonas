Notes (not published): first post of the series. Short on the TrueNAS switch (Guido 2026-12-11: less
about what was and what was tried, more about the development). Sources: docs/plan.md. First person
singular, English. About 900 words.

---

# Build Your Own NAS: a control panel for plain Debian

My NAS at home ran TrueNAS for years. It worked, but it felt more and more like an appliance you work around rather than a computer you run: the apps are Docker Compose underneath, yet TrueNAS writes those files itself and wraps its own layer around them. So I moved it to plain Debian 13, over the network, without ever plugging in a screen. The pools, the apps and their data came along unchanged.

That left me with exactly what I wanted underneath: ZFS pools, ordinary compose files and systemd timers, all in the places Debian expects them. What it didn't leave me with is a decent way to look after it all. Cockpit runs, but it is very basic, and ZFS, apps and shares end up spread over separate plugins and tools. So I'm building my own: **byonas**, short for Build Your Own NAS.

## What byonas is

A web control panel you install as a package on a Debian machine you set up yourself, on hardware you chose. The first version covers what I actually use a NAS for:

- **Storage:** pools with their health, capacity and scrubs; datasets with quotas and the properties that matter; snapshots, by hand and on a schedule.
- **Disks:** SMART status and test results, and which pool and vdev each disk belongs to.
- **Apps:** Docker Compose stacks: start, stop, update, logs, edit the compose file.
- **Shares:** NFS exports.
- **System:** services, apt updates, a network overview.
- **Alerts:** mail when ZFS, SMART or a scrub has something to say.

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

The scariest bugs in a NAS panel are the ones that delete things. So I don't develop against real disks: I use a Debian 13 virtual machine with a small ZFS pool made of plain files. It behaves like the real thing, and a mistake in "delete snapshot" costs me a few gigabytes of sparse files.

```bash
truncate -s 2G /var/tmp/disk1.img /var/tmp/disk2.img /var/tmp/disk3.img /var/tmp/disk4.img
zpool create devpool raidz1 /var/tmp/disk1.img /var/tmp/disk2.img /var/tmp/disk3.img /var/tmp/disk4.img
```

My own NAS is the first real install, once the panel can be trusted with it. byonas is open source under the Apache 2.0 license; the code goes public as soon as there is something you can install.

## Next

The next post is about the skeleton: the daemon, how the web side talks to it over the socket, and the first screen, an overview of the pools. I'll write about every step here, including the ones that go wrong.

Notes (not published): fifth post, asked for by Guido on 2026-12-14 ("een how to install blog met 2
routes, nieuwe machine en bestaande machine (met bijv. truenas)"). A how-to, not a progress report.
First person singular, English, about 2300 words. Sources: README, packaging/, scripts/dev-vm.sh
(the ZFS install as tested), ~/develop/infra/nas/plan-debian13.md and the NAS itself (TrueNAS 25.10
to Debian 13 on 2026-12-10: altroot import, ix-apps canmount=noauto, rendered compose files,
the permissions container, iptables for Docker).

Download: the .deb is on the GitHub releases page of gsid-nl/byonas (0.1.0 since 2026-12-14,
0.2.0 since 2026-12-15, 0.3.0 with the arm64 .deb since 2026-12-15; a version tag builds and
publishes it). If the download moves, change the "Get byonas" section and the
commands that use the file name.

Screenshots (2026-12-14, headless Chromium on the dev VM): 05-new-pool.png (Storage, New pool with
the free NVMe disk ticked), 05-read-only.png (the overview with byonasd -read-only; the broken app
is the VM's test stack). Published 2026-12-14 as byonas-installing; release 0.1.0 with the .deb
on GitHub the same day.

Screenshots retaken on 2026-12-15 in the new style (Tailwind + shadcn-vue): light on the left, dark on the right, in one image.

2026-12-15: install with scripts/install.sh (one command, as in the README) instead of downloading the .deb by hand; the .deb stays as the way by hand. Raw main URL, because release 0.1.0 has no install.sh asset yet (releases/latest/download/install.sh gives 404 until the next release).

2026-12-15: release 0.2.0 has install.sh among its files, so the command takes it from releases/latest/download/install.sh (README and the live post too).

---

# Build Your Own NAS: installing byonas, on a new machine or the one you have

The previous posts were about building byonas. This one is about installing it. byonas is not an operating system: it's a package for Debian 13. So installing it means having Debian 13 first, with ZFS, and then one install command for byonas. There are two ways to get there. You start with an empty machine, or you start with a NAS that already holds your data, maybe one that runs TrueNAS today. Both are below, and the second one is the route my own NAS took.

A word of warning first. byonas is young. It runs my NAS every day and I trust it with my data, but it hasn't seen many machines other than mine yet. Read what a button does before you press it, and start with the read-only mode described further on if the machine already holds data you care about.

## What you need

- A 64-bit machine: an x86-64 PC (amd64), or a 64-bit ARM board (arm64) such as a Raspberry Pi 4 or 5 with the 64-bit Raspberry Pi OS, which is Debian 13 underneath. I test the arm64 package in an emulated arm64 machine; I haven't run it on a real Pi yet.
- A separate disk for the system, a small SSD is plenty. Your data disks stay out of the Debian installation: byonas makes pools only on disks that are completely free.
- Disks for the data. Two for a mirror is the minimum I would trust; more for RAID-Z.
- A screen and a keyboard for the installation. You won't need them afterwards, but you will regret not having one when the network doesn't come up.

## Get byonas

byonas is installed with one command, run on the NAS itself:

```bash
curl -fsSL https://github.com/gsid-nl/byonas/releases/latest/download/install.sh | sudo sh
```

(`wget -qO-` instead of `curl -fsSL` works too.) The script checks the machine first: Debian 13 (or Raspberry Pi OS) on amd64 or arm64, whether ZFS is there, who may log in. Then it downloads the newest release from GitHub, checks it against the release's `SHA256SUMS` and installs it with apt, so the packages byonas needs come along. It asks its questions before it changes anything, and changes nothing at all until every check has passed: whether to install ZFS when it isn't there, and which account may log in when nobody is in the `sudo` group yet.

Rather do it by hand? The .deb is on the [releases page](https://github.com/gsid-nl/byonas/releases): `sudo apt install ./byonas_<version>_amd64.deb`, or the `_arm64.deb` on an ARM board. There is no apt repository yet; I'll add one once the version numbers mean something.

## Route 1: a new machine

### Install Debian 13

Download the netinst image of Debian 13 from [debian.org](https://www.debian.org/download), put it on a USB stick and boot the machine from it. The installer asks a handful of questions. Three of them matter here:

- **The root password.** Leave it empty. Debian then locks the root account and puts the user you create next in the `sudo` group. That user is also the one you log in to byonas with: byonas accepts the Linux accounts of the `sudo` group, checked through PAM like any other login.
- **The disk.** Pick the system SSD and nothing else. "Guided, use entire disk" is fine, as long as it is the right disk. If you can, unplug the data disks during the installation, so that it can't pick them by mistake.
- **The software.** Untick the desktop environment, tick "SSH server" and "standard system utilities". A NAS doesn't need a desktop.

After the reboot, log in over SSH with the user you made.

### Add ZFS

The install command offers to do this for you: say yes when it asks. It turns on the `contrib` section, keeps the file it changed next to it as `.byonas-bak`, installs the packages below, and with Secure Boot on it has the module's key confirmed at the next boot. What it does, by hand:

ZFS is in Debian, but in the `contrib` section, because its license doesn't mix with the kernel's. Add `contrib` to the package sources. On a new Debian 13 they are in `/etc/apt/sources.list.d/debian.sources`; put `contrib` after `main` on every `Components:` line:

```
Components: main contrib non-free-firmware
```

(If your machine has `/etc/apt/sources.list` instead, add `contrib` after `main` on each `deb` line.) Then install ZFS. It comes as a kernel module that DKMS builds for your kernel, so it needs the kernel headers:

```bash
sudo apt update
sudo apt install linux-headers-amd64 zfs-dkms zfsutils-linux
```

On an ARM machine the headers are `linux-headers-arm64`; on Raspberry Pi OS they belong to the Pi's own kernel: `linux-headers-rpi-2712` on a Pi 5, `linux-headers-rpi-v8` on a Pi 4.

The installation shows a note about the license; that's the same incompatibility, and it doesn't affect you. Building the module takes a few minutes. Every kernel update later rebuilds it by itself.

### Install byonas

Run the install command from "Get byonas" above. It installs two services, `byonasd` (root, on a unix socket only) and `byonas-web` (its own unprivileged user), and starts them. Open `https://<your NAS>:8443` in a browser. byonas made a self-signed certificate for itself, so the browser complains once; accept it, and log in with your Debian user and password.

### Your first hour

The overview starts nearly empty, which is correct: there is nothing to keep safe yet.

- **Disks**: every disk with its health, from SMART.
- **Storage**: New pool joins free disks into a pool: pick the disks and a layout (mirror, RAID-Z), and the form explains what each choice costs. byonas uses the disks' stable names, so a pool doesn't care which port a disk is plugged into. Then datasets in the pool, one per kind of data (photos, documents, media), each with its own snapshot schedule.
- **Shares**: NFS and SMB. byonas offers to install the server you need when you make the first share, and SMB gets accounts for the people in the house that can only reach their shares, not log in.
- **Alerts**: where mail goes. ZFS, smartd and mdadm already report problems to root; byonas sends that mail on through your own mail account. Do this one early: a NAS that can't tell you something is wrong is only quiet.
- **System, HTTPS**: a real certificate, so the browser stops complaining and passkeys work. byonas gets one from Let's Encrypt through your DNS provider's API (ClouDNS for now), or uses one you already have (see `/etc/default/byonas-web`). The same file puts byonas on port 443.
- **Apps**: Docker Compose apps, one folder per app in `/opt/stacks`. byonas doesn't install Docker for you, because there are two good choices: Debian's own (`sudo apt install docker.io docker-compose`) or Docker's packages. Pick one, and the Apps page takes it from there.
- **Backups**: other machines back up to the NAS, as described in the [previous post](https://gsid.nl/en/blog/byonas-backups-and-cloud-sync).

![New pool on the Storage page: only free disks are offered, and the panel beside the form explains each choice.](img/05-new-pool.png)

## Route 2: a machine you already have

### It already runs Debian 13

Then you only need the ZFS step from route 1 if ZFS isn't there yet, and the byonas package. byonas takes the machine as it finds it. Pools that are imported show up as they are. NFS shares come from `/etc/exports`, and byonas changes only the lines of the shares you edit. Compose apps are read from `/opt/stacks/<app>/compose.yaml`, the layout Dockge uses, so a machine that ran Dockge needs nothing else.

Before you trust byonas with a machine that holds data, let it look without touching. Put this in `/etc/default/byonasd`:

```bash
BYONASD_ARGS="-read-only"
```

and restart it with `sudo systemctl restart byonasd`. Now every page works, and every change is refused with a message that says why. Nothing changes by itself between installing byonas and this step: the snapshot timer only works on datasets you gave a schedule in byonas, and the backup timer does nothing until backups are set up. I ran my own NAS like this for days. When you're happy with what you see, empty the line again and restart.

![The overview of my test VM in read-only mode: the badge in the menu says so, everything shows (including a test app that is broken on purpose), and nothing can be changed.](img/05-read-only.png)

### It runs TrueNAS SCALE

This is the route my NAS took, from TrueNAS 25.10. The good news is that TrueNAS SCALE is Debian underneath, with OpenZFS and Docker. Your pools are normal ZFS pools and your apps are normal compose files, so nothing has to be copied: you replace the system disk and keep everything else. It takes an afternoon, most of it spent checking.

**Before you start, on TrueNAS:**

- Make sure the pools are healthy and had a recent scrub.
- Don't upgrade the pools, not now and not on Debian later while going back is still an option. Debian 13 has OpenZFS 2.3, which imported the pools of my TrueNAS 25.10 without complaint. If yours uses a feature that Debian's OpenZFS doesn't know, `zpool import` will say so and refuse; don't force it.
- Write down what TrueNAS does for you: the shares and who may use them, the users and their uid (`id <name>`), the network settings, and for each app its ports and where its data lives. TrueNAS keeps all of that in its own database, and none of it comes along by itself.
- Download the configuration export of TrueNAS. You won't use it on Debian, but it is half of your way back.
- Copy the compose files of your apps somewhere safe. TrueNAS renders one per app, at `/mnt/.ix-apps/app_configs/<app>/versions/<version>/templates/rendered/docker-compose.yaml`.

**Keep the way back.** Install Debian on a new SSD and take the TrueNAS boot disk out, or at least leave it alone. If anything goes wrong, you put it back and TrueNAS starts as if nothing happened. I did mine without a screen, starting Debian from the running TrueNAS with kexec, and it worked, but it cost me an evening of not being able to reach the machine. Use a screen.

**Install Debian and ZFS** as in route 1. Leave the data disks connected this time if you have to, but be very sure which disk you give the installer.

**Import the pools.** First see what's there without importing anything:

```bash
sudo zpool import
```

That lists the pools it finds and says whether it can import them. TrueNAS imports its pools under `/mnt`: a pool `tank` has its datasets in `/mnt/tank`, and every share and app on TrueNAS uses those paths. The dataset properties don't say `/mnt`, though; TrueNAS adds it at import time (ZFS calls that the altroot). Do the same on Debian and all the paths stay as they were:

```bash
sudo zpool import -f -N -R /mnt tank
sudo zfs mount -a
```

`-f` is needed once, because the pool was last used by another system. One more thing TrueNAS does: the dataset that holds its apps (`ix-apps`, mounted at `/mnt/.ix-apps`) is set not to mount by itself, and neither are the datasets under it. If your apps keep their data there, and TrueNAS apps usually do, in `/mnt/.ix-apps/app_mounts/<app>`, they have to be mounted by name, the parent first.

A pool imported with an altroot isn't remembered for the next boot either, so a small script does all of this at every start. Put your pools after `for p in`, and the pool that holds `ix-apps` in the last loop:

```bash
#!/bin/sh
# /usr/local/sbin/nas-pools-import: import the pools under /mnt, as TrueNAS did.
set -e
udevadm settle
for p in tank; do
    zpool list "$p" >/dev/null 2>&1 || zpool import -N -R /mnt "$p"
done
zfs mount -a
# ix-apps and everything under it do not mount by themselves: parent first.
for d in $(zfs list -H -o name -r tank/ix-apps); do
    [ "$(zfs get -H -o value mounted "$d")" = yes ] || zfs mount "$d"
done
```

and a systemd unit runs it before Docker and the NFS server start:

```ini
# /etc/systemd/system/nas-pools.service
[Unit]
Description=Import the ZFS pools under /mnt, as TrueNAS did
Requires=zfs-load-module.service
After=zfs-load-module.service
Before=docker.service containerd.service nfs-server.service smbd.service

[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/sbin/nas-pools-import

[Install]
WantedBy=multi-user.target
```

```bash
sudo chmod +x /usr/local/sbin/nas-pools-import
sudo systemctl enable nas-pools.service
```

Also check that no two datasets want the same mountpoint; I had an old copy of `ix-apps` on the other pool that did.

**Install byonas**, and start it read-only as described above. Now it shows your pools, disks and snapshots, and you can compare with your notes.

**The apps.** Install Docker (see the Apps step of route 1). If containers start but their ports can't be reached, install `iptables` as well. Then each app gets a folder in `/opt/stacks` with its compose file:

```bash
sudo mkdir -p /opt/stacks/jellyfin
sudo cp jellyfin-docker-compose.yaml /opt/stacks/jellyfin/compose.yaml
```

The rendered files are almost usable as they are. Remove the `permissions` service and the `depends_on` that points at it: on TrueNAS it fixes the ownership of the app's folders before the app starts. Remove anything that only TrueNAS understands, and check the group ids. TrueNAS gives the GPU's `render` group id 107, on my Debian it is 993 (`getent group render`). Keep the images, ports, paths and the user the app runs as; TrueNAS runs apps as uid 568, and their files belong to that uid, so the app has to keep it. Start them from the Apps page and check them one by one: same ports, same paths, same user means the app finds its settings and doesn't know it moved.

**Shares and users.** NFS shares are made again in byonas (or in `/etc/exports`), with the paths under `/mnt` as before. SMB accounts don't come along either, since TrueNAS keeps them in its own database: make them again on the Shares page. Before you do, see who owns the files (`ls -ln`), so the new accounts and groups get access to what they need.

**Then let go.** When everything runs, turn read-only off, give it a few days, and only then reuse the old TrueNAS boot disk. Until then, the way back is to shut down, swap the disk, and boot.

## Updating and removing

An update of byonas is the same install command again: it sees the version that runs and installs the newest release over it. Your settings stay: byonas keeps them in the files Debian uses (`/etc/exports`, the Samba configuration, systemd units, compose files) and a few of its own in `/etc/byonas` and `/var/lib/byonas`. Debian's own updates are on the System page, or run by themselves with unattended-upgrades, which byonas can install for you.

Removing it is `sudo apt remove byonas`. What you are left with is a normal Debian machine with normal ZFS pools, normal shares and normal compose files. That was the point from the start: byonas is a way to run the machine, not a place your data is locked into.

## Next

This post will change as byonas does: an apt repository, and Ubuntu as the first distribution after Debian. If you install it and something in here is wrong or missing, I'd like to hear it.

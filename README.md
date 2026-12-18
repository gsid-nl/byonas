# byonas

**Build Your Own NAS.** A web control panel for a NAS on plain Debian. A NAS has one job: keep
your data safe and available. byonas makes a self-built NAS good at that, and easy to run.

## What it does

- **Storage**: ZFS pools, datasets and automatic snapshots; replacing a failed disk; disks with their
  SMART health and how busy they are.
- **Shares**: NFS and SMB, accounts for housemates, Time Machine for Macs, and the search field of
  the Finder answered by the NAS.
- **Apps**: Docker Compose stacks in `/opt/stacks`, with update checks per container, and a
  graphics chip for the apps that convert video.
- **Backups**: the other machines in the house (Linux and Windows) back up to the NAS with
  restic, through a small agent that updates itself; files come back from the browser. A folder
  on a Linux machine can be kept in sync with the NAS, and a tray icon on the machine says how its
  backups and syncs go.
- **Off-site copy**: the NAS itself, encrypted, to an SFTP server or a cloud account every day,
  with a recovery sheet to get it back without byonas.
- **Cloud**: folders kept in step with Google Drive, Dropbox and OneDrive, and Nextcloud as your
  own cloud on the NAS in a few questions, with a database dump and a snapshot before every
  update.
- **Alerts**: by mail, for what needs attention: a failing disk, a full pool, a missed backup.
- **System**: updates, services, the network (with a rollback if you lock yourself out),
  Let's Encrypt and passkeys, and the graphics chips: whether driver, firmware and video in hardware
  work, with one click for the packages that are missing.
- **VPN**: your phone and laptop reach home from anywhere, with a QR code per device (WireGuard); a
  machine with the byonas agent turns it on by itself when it is away. And the NAS connects to other
  networks as a WireGuard or OpenVPN client. Step by step: [docs/vpn.md](docs/vpn.md).

## How it stays out of your way

- byonas does not ship an operating system. You install Debian yourself, on hardware you
  choose, and add byonas as one package.
- Settings stay where Debian keeps them: `/etc/exports`, `smb.conf`, compose files, systemd
  units. byonas changes only what you change, and leaves what it does not understand alone.
- Take byonas away and you still have a normal Debian machine with normal ZFS pools.
- ZFS is recommended, not required: without it byonas still watches mdadm arrays and
  filesystems.

## Status

0.7.2. It runs my own NAS; expect rough edges, and changes before 1.0. 0.7.1 and 0.7.2 free a disk
taken out of a pool on Disks at once. New in 0.7.0: replacing a disk goes in the steps it takes in the machine,
and every pool has Settings: its scrub and TRIM
schedule, using the space of bigger disks, and taking a disk out of the pool. 0.6.1 moved replacing a
disk to its own card on Disks, and pools made by TrueNAS show their disks by name. 0.6.0 brought replacing a failed disk (also a disk that
still works, or a cache or spare disk), and a pool that lost its disks goes on once they are back. 0.5.1
brought a laptop with the byonas agent that turns the VPN on by itself when it is away, the name of the
house following its internet address, and repairs for what went wrong when disks, the power and updates
failed in a day of tests, such as a full system disk that emptied `smb.conf`. 0.5.0 brought the search field of the
Finder on a Mac, answered by the NAS per SMB share (tested with Samba's own search client, not yet with
a real Mac). 0.4.1 brought the steps per device for the VPN, and a Linux
desktop set up with one command. 0.4.0 brought the NAS as a WireGuard server, so that your phone and
laptop reach home from outside. 0.3.4 brought signed releases, and byonas saying when there is a new
version and installing it with one button. 0.3.3 brought how busy the disks are, on the Overview and
per disk, and a tray icon that opens its own menu instead of the browser. 0.3.2 brought a graphics
chip for an app with one tick, and NVIDIA's container toolkit with one click. 0.3.0 brought packages
for arm64 (a Raspberry Pi 4 or 5 with the 64-bit Raspberry Pi OS, or another 64-bit ARM machine with
Debian 13), and agents that keep trusting the NAS when its certificate is renewed or moves to Let's
Encrypt. 0.2.0 brought the backup agent for Windows, agents that update themselves, folder sync
between a machine and the NAS, a tray icon with notifications on the machines that back up, the
off-site copy, Nextcloud in a few questions, the graphics chips, install.sh, and a new look that
fits a phone. The plan is in [docs/plan.md](docs/plan.md); the build is written up step by step on
the [GSID blog](https://gsid.nl/en/blog/tag/byonas).

## Installing

byonas needs Debian 13 (trixie) on amd64 or arm64, or Raspberry Pi OS based on it (a Raspberry
Pi 4 or 5 with the 64-bit system). One command checks the machine, downloads the newest release,
checks the release's signature and checksums and installs it with apt:

    curl -fsSL https://github.com/gsid-nl/byonas/releases/latest/download/install.sh | sudo sh

(`wget -qO-` instead of `curl -fsSL` works too; without sudo, become root with `su -` and end in
`| sh`.) It asks its questions first and changes nothing before every check has passed: whether
to install ZFS when it is not there (it turns on Debian's `contrib` section for that, keeping the
changed file as `.byonas-bak`, and with Secure Boot on it has the module's key confirmed at the
next boot; missed that screen, run it again), and which account may log in when nobody is in the `sudo` group yet. The comments at
the top of [scripts/install.sh](scripts/install.sh) say how to answer without a terminal. To do it
by hand instead: download the .deb for your machine from the
[releases page](https://github.com/gsid-nl/byonas/releases) and run
`sudo apt install ./byonas_*_amd64.deb` (or `_arm64.deb`).

Releases are signed from 0.3.4 on. To check one by hand, download `SHA256SUMS` and
`SHA256SUMS.asc` next to the .deb, and
[packaging/release-key.asc](packaging/release-key.asc) from this repository:

    sqv --keyring release-key.asc SHA256SUMS.asc SHA256SUMS && sha256sum -c --ignore-missing SHA256SUMS

Then open `https://<your NAS>:8443` and log in with an account in the `sudo` group.

The [byonas series on the GSID blog](https://gsid.nl/en/blog/tag/byonas) has a post on installing
it, on a new machine and when moving over from TrueNAS SCALE.

byonas says when there is a new version, and installs it with one button on the System page, under
Updates. Running the install command again does the same. Every setting stays as it is, and the
agents on the other machines update themselves once the NAS has the new version.

Trying it on a NAS that already holds data? Set `BYONASD_ARGS="-read-only"` in
`/etc/default/byonasd` and restart byonasd: every page shows, every change is refused.

## How it fits together

- **byonasd** runs as root and listens only on a unix socket. It knows a fixed list of named
  actions with checked arguments, and refuses anything else.
- **byonas-web** runs unprivileged, serves the web app over HTTPS on port 8443, and asks
  byonasd for everything that needs root.
- **Login** is your Linux account (a member of `sudo`), checked through PAM, and passkeys after
  that. Whoever logs in can do what root can on the NAS (an app's compose file alone gives that),
  so treat the login as the root password and keep the panel off the internet.
- **byonas-agent** runs on the machines that back up to the NAS.

The details, part by part, are in [docs/how-it-works.md](docs/how-it-works.md). What byonas
does when a disk, the power or an update fails, and how to recover: [docs/failures.md](docs/failures.md).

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
with `scripts/dev-vm.sh ssh sudo passwd dev`. With `BYONAS_VM_ARCH=arm64` the same script makes
an arm64 VM (emulated, so slow: the first boot takes about an hour) on ports 2298 and 8092; give
`deploy` an arm64 .deb, such as the one the release workflow builds on GitHub's arm64 runner.

### Releasing

Push a version tag, such as `0.3.4`. GitHub builds the packages for amd64 and arm64 into a draft
release; `scripts/sign-release.sh 0.3.4` then checks the draft, signs it and publishes it. The
private key (`scripts/release-key.sh` made it) is only on the maintainer's machine, so nobody can
publish a signed release with access to GitHub alone.

## License

Apache-2.0, see [LICENSE](LICENSE).

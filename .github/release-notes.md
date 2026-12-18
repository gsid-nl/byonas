byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- A disk taken out of a pool shows up as free on Disks at once, not a moment later.
- A disk with the label of a pool it is no longer part of is called that on Disks ("Left pool tank,
  which left its label on it: Erase frees it"), not a disk of a pool that is not imported.

0.7.1 cleared that label itself, so a disk taken out of a pool no longer needs Erase first; see [the
notes of 0.7.1](https://github.com/gsid-nl/byonas/releases/tag/0.7.1).

0.7.0 brought the Settings of a pool (its scrub and TRIM schedule, using the space of bigger disks,
taking a disk out of the pool) and replacing a disk in the steps it takes in the machine; see [the
notes of 0.7.0](https://github.com/gsid-nl/byonas/releases/tag/0.7.0).

0.6.0 brought replacing a disk and resuming a pool that lost its disks, and 0.6.1 moved replacing to
the disk's own card on Disks; see [the notes of 0.6.0](https://github.com/gsid-nl/byonas/releases/tag/0.6.0)
and [When something breaks](https://github.com/gsid-nl/byonas/blob/main/docs/failures.md).

Coming from 0.5.0 or older? Update soon: those could lose your Samba settings. With a completely full
system disk, saving a share emptied `smb.conf` and said it had worked. 0.5.1 fixed that, and brought a
laptop that turns the VPN on by itself when it is away from home. See [the notes of
0.5.1](https://github.com/gsid-nl/byonas/releases/tag/0.5.1).

Coming from a version before 0.3.4? Update soon: 0.3.4 closed a security hole, and this version has
that fix too. What it was is in [the notes of
0.3.4](https://github.com/gsid-nl/byonas/releases/tag/0.3.4).

## Install

On Debian 13 (amd64 or arm64, or Raspberry Pi OS based on it), one command checks the machine,
downloads this release, checks its signature and checksums and installs it with apt:

    curl -fsSL https://github.com/gsid-nl/byonas/releases/download/@VERSION@/install.sh | sudo BYONAS_VERSION=@VERSION@ sh

Or download the .deb for your machine (here amd64) and install it with apt:

    sudo apt install ./byonas_@VERSION@_amd64.deb

Then open `https://<your NAS>:8443` and log in with an account in the `sudo` group.

## Updating

Press Update byonas on the System page, under Updates (from 0.3.4 on), run the install command
again, or install the new .deb with apt: every setting stays as it is.
The agents on the other machines update themselves within a minute of the NAS having the new
version.

The [byonas series on the GSID blog](https://gsid.nl/en/blog/tag/byonas) has a post on installing
it, on a new machine and when moving over from TrueNAS SCALE.

## The files

- `byonas_@VERSION@_amd64.deb` and `byonas_@VERSION@_arm64.deb`: byonas itself, for the NAS
  (arm64: a Raspberry Pi 4 or 5 and other 64-bit ARM boards).
- `byonas-agent-linux-amd64`, `byonas-agent-linux-arm64` and `byonas-agent-windows-amd64.exe`:
  the backup agent for the other machines in the house (Linux on Intel/AMD and 64-bit ARM,
  Windows 10 and 11 on Intel/AMD). Each is a single program: no package, nothing to unpack.
  You do not need to download it from here: the NAS serves the same file, and its Backups page
  shows the commands that install the agent and pair the machine. They are here for reference.
- `install.sh`: the install command above.
- `SHA256SUMS`: the checksums of the files above.
- `SHA256SUMS.asc`: the signature of `SHA256SUMS`, made with
  [the byonas release key](https://github.com/gsid-nl/byonas/blob/main/packaging/release-key.asc).

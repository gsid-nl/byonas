byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- Replacing a disk goes in the steps it takes in the machine: take it out of the pool, take it out
  of the NAS, put the new one in, add that one to the pool. Each step is read from ZFS and the disks
  as they are, so a reload or a restart between two steps finds the same place. A disk that was
  pulled, or died, is still named by its model and serial number.
- Every pool has Settings, behind a button on its card:
  - how often it is scrubbed, and with SSDs in it trimmed: off, weekly or monthly. Monthly is what
    Debian does by itself, and stays the default;
  - for a pool with SSDs, trimming at once, as ZFS frees blocks;
  - Use the full space, after bigger disks took the place of smaller ones;
  - taking a disk out of the pool: a disk out of a mirror, a cache, log or spare disk, or a whole
    mirror whose data ZFS first moves to the rest of the pool. That moving shows its progress on the
    card, with Stop. Before anything happens, byonas says what it costs, and it does not offer what
    ZFS cannot do, such as taking a disk out of a RAID-Z group.
- Alerts, Who mails names each pool's scrub schedule, and warns about a pool that is never scrubbed.

Taking disks out of a pool was tested on virtual machines, not yet on a real NAS. If it does not work
for you, [tell me](https://github.com/gsid-nl/byonas/issues).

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

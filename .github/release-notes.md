byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- How busy the disks are. The Overview shows the busiest disk, how much of the time programs waited
  for a disk, and what is read and written, now and over the last hour or day. Disks shows it per
  disk, with the time a read or write takes. Before, a NAS held up by its disks looked idle, because
  waiting for a disk counts as idle time of the processor. Measuring does not wake a sleeping disk.
- A click on the tray icon of the backup agent opens its menu instead of the browser. The menu now
  also says when the next backup starts, which NAS the agent talks to and whether it is connected,
  and the version of the agent. "Open the Backups page" still goes to byonas, and
  `byonas-agent status` prints the same.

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

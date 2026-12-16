byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- An app gets a graphics chip with one tick in its compose form, to convert video in hardware
  (Jellyfin, Plex, Immich). For Intel and AMD byonas writes the chip's device and its group, for
  NVIDIA a reservation. System, Graphics names the apps that use each chip.
- NVIDIA's container toolkit, which Debian does not have, installs with one click from NVIDIA's own
  repository, pinned to the toolkit alone. Docker restarts after it, and so do the apps.
- Fewer warnings: an HTTPS certificate that is fine, a graphics chip in an app and the powers
  Docker gives every container are no longer pointed out. The certificate is when renewing it
  keeps failing, or in its last week.
- A compose file with an empty list in it is no longer rewritten when you only open its form.

## Install

On Debian 13 (amd64 or arm64, or Raspberry Pi OS based on it), one command checks the machine,
downloads this release, checks it against `SHA256SUMS` and installs it with apt:

    curl -fsSL https://github.com/gsid-nl/byonas/releases/download/@VERSION@/install.sh | sudo BYONAS_VERSION=@VERSION@ sh

Or download the .deb for your machine (here amd64) and install it with apt:

    sudo apt install ./byonas_@VERSION@_amd64.deb

Then open `https://<your NAS>:8443` and log in with an account in the `sudo` group.

## Updating

Run the install command again, or install the new .deb with apt: every setting stays as it is.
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

byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- Packages for arm64: a Raspberry Pi 4 or 5 with the 64-bit Raspberry Pi OS, or another 64-bit
  ARM machine with Debian 13. install.sh picks the right one and knows the Pi's kernel headers
  for ZFS. Tested on an emulated arm64 machine, not yet on a real Pi.
- The overview names ARM processors and boards, and lists the graphics in an ARM chip, such as
  a Pi's V3D.
- The agents keep trusting the NAS when its certificate is renewed or moves to Let's Encrypt:
  a renewed self-signed certificate keeps its key, and the NAS tells the agents what to trust.
  An agent of 0.2.0 learns this after it has updated itself; nothing to do by hand.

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

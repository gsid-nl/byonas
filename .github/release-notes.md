byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- The backup agent for Windows 10 and 11: a service that backs up from a shadow copy, so open
  files are read as they were at one moment.
- The agents update themselves when the NAS has a newer one (once by hand for a 0.1.0 agent:
  the Backups page shows the command).
- Folder sync: a folder on a Linux machine kept in step with a folder on the NAS, with deletes
  held until you allow them and both versions kept when both sides changed a file.
- A tray icon on the machines that back up, which says how the backups and syncs go and
  notifies when something fails or waits for you; `byonas-agent status` says the same in a
  terminal.
- The off-site copy of the NAS itself, Nextcloud in a few questions, the graphics chips under
  System, starting an app from an image, and a new look that fits a phone.
- install.sh: one command that checks the machine and installs the newest release.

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

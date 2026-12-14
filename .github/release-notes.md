byonas is a web control panel for a NAS on plain Debian 13.

## Install

On Debian 13 (amd64), one command checks the machine, downloads this release, checks it against
`SHA256SUMS` and installs it with apt:

    curl -fsSL https://github.com/gsid-nl/byonas/releases/download/@VERSION@/install.sh | sudo BYONAS_VERSION=@VERSION@ sh

Or download `byonas_@VERSION@_amd64.deb` and install it with apt:

    sudo apt install ./byonas_@VERSION@_amd64.deb

Then open `https://<your NAS>:8443` and log in with an account in the `sudo` group.
The [byonas series on the GSID blog](https://gsid.nl/en/blog/tag/byonas) has a post on installing it, on a new machine and
when moving over from TrueNAS SCALE.

## The files

- `byonas_@VERSION@_amd64.deb`: byonas itself, for the NAS.
- `byonas-agent-linux-amd64` and `byonas-agent-linux-arm64`: the backup agent for the other
  machines in the house (Intel/AMD and 64-bit ARM). Each is a single program, a static Linux
  executable: no package, nothing to unpack. You do not need to download it from here: the NAS
  serves the same file, and its Backups page shows the commands that install the agent and pair
  the machine. They are here for reference.
- `SHA256SUMS`: the checksums of the files above.

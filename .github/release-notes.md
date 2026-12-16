byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

- Searching a share from a Mac: the NAS can answer the search field of the Finder itself, where a Mac
  otherwise goes through every folder over the network. Turn it on per share, under Shares, SMB, Edit:
  Search from a Mac. It is off until you do.
- It finds files by any part of their name, and by kind, size and date, and not by the text inside
  them. New and renamed files can be found within seconds, however they got there, and an account
  finds only the files it may open.
- No Elasticsearch needed: byonas answers Samba itself, with a list of names in one file on the system
  disk. [How it works](https://github.com/gsid-nl/byonas/blob/main/docs/how-it-works.md#spotlight-search).

This was tested with Samba's own search client, not yet with a real Mac. If you have one,
[tell me](https://github.com/gsid-nl/byonas/issues) whether it works for you.

New in 0.4.1 and 0.4.0, if you skipped them: your phone and laptop reach your NAS from outside, with
the NAS as a WireGuard server and the steps for each device. See the notes of
[0.4.0](https://github.com/gsid-nl/byonas/releases/tag/0.4.0) and
[0.4.1](https://github.com/gsid-nl/byonas/releases/tag/0.4.1).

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

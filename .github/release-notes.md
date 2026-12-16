byonas is a web control panel for a NAS on plain Debian 13.

## New in this release

Update soon: 0.5.0 and older could lose your Samba settings. With a completely full system disk, saving
a share emptied `smb.conf` and said it had worked. A full disk now gives an error, and you keep the
settings you had. The network settings had the same fault.

- A laptop that backs up to the NAS finds its own way home: on the VPN page, Add device lists the
  machines with a byonas agent, and one click gives one access. It turns the VPN on when it is away and
  off when it is home, on Linux (with NetworkManager) and Windows. Its tray icon has a switch for it.
- The name of your house can follow its internet address (dynamic DNS), for a domain at ClouDNS. Turn it
  on on the VPN page.
- The update button works again after an update that was cut off, by a power cut for example.
- A pool with no room left is called full, and the overview says what to remove first. A pool that lost
  its disks no longer keeps a scrub waiting forever: byonas says how to get it going again.
- A machine you removed from the Backups page can be paired again with a new code.
- [When something breaks](https://github.com/gsid-nl/byonas/blob/main/docs/failures.md): what byonas does
  when a disk, the power or an update fails, and how to recover.

The VPN of the agent was tested on virtual machines, not yet on a laptop in a real hotel. If it does not
find its way home, [tell me](https://github.com/gsid-nl/byonas/issues).

New in 0.5.0, if you skipped it: searching a share from a Mac. See [the notes of
0.5.0](https://github.com/gsid-nl/byonas/releases/tag/0.5.0).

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

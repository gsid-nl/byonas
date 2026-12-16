# When something breaks

What byonas does when a disk, the power or an update fails, and how you get the NAS going again.
Each case here was tried on a virtual machine: disks pulled out, pools filled to the last byte, the
plug pulled, byonasd killed halfway. What a test cannot copy is a disk that dies slowly; for that
there are the SMART checks and the scrubs.

Commands below are for a shell on the NAS, over ssh or with a keyboard and a screen, as a user who
may use `sudo`.

## A disk fails

**In a mirror or RAID-Z.** Shares and apps go on. The overview says the pool is DEGRADED, and a mail
goes out when mail is set up. Check the cable first: when the disk comes back, ZFS brings it up to
date by itself. Is it really dead, then replace it. byonas has no button for that yet:

```
zpool status tank                                  # the name of the failed disk
ls -l /dev/disk/by-id                              # the name of the new one
sudo zpool replace tank OLD /dev/disk/by-id/NEW
```

**The only disk of a pool, or more disks than its layout can miss.** ZFS stops the pool: it is
SUSPENDED. Programs that use it hang until it is back, byonas itself and the other pools go on.
byonas refuses a scrub or a change of that pool, because those would hang too. Connect the disks
again and run:

```
sudo zpool clear tank
```

The pool goes on where it was. If that command hangs or fails, restart the NAS with the disks
connected. A file that was being written at that moment can be damaged: the overview then speaks of
permanent data errors, and `sudo zpool status -v tank` names the file. Put it back from a snapshot or
a backup, and run a scrub.

**While a pool is being made.** You get the error from ZFS and there is no half pool. Connect the
disk and try again. If byonas says a disk is in use by a pool you do not have, erase that disk on the
Disks tab first.

**While a disk is being erased.** byonas says the disk disappeared. Erase it again when it is back.

## A pool is full

Nothing can be written to it any more, files that are there stay whole, and the overview says the
pool is full. Remove snapshots first, on the Snapshots tab: a file you delete stays on the disks for
as long as a snapshot has it. ZFS keeps a little room to itself, so removing always works.

A pool is at its best below 80% full. byonas warns well before it is full.

## The system disk is full

Saving a setting gives an error, and the old setting stays as it was. Logging in and looking around
still work. These usually take the room:

```
sudo journalctl --vacuum-size=200M                 # old logs
sudo apt-get clean                                 # downloaded packages
docker system df                                   # what Docker keeps
```

byonas 0.5.0 and older had a mistake here: saving a share with a completely full system disk left
`/etc/samba/smb.conf` empty, and said it had worked. The shares were gone until you made them again.

## The power goes out

**At any moment.** Settings are written to a new file first, which takes the place of the old one only
when it is safely on the disk. You have the old setting or the new one, never half of one. ZFS works
the same way.

**Within two minutes after a network change.** A change you have not confirmed is taken back at the
next start. This can take a few minutes: byonas starts after the network, and Debian first waits about
two minutes for a network that does not come up. So give it five minutes before you get a screen and
a keyboard.

**While updates are being installed.** The NAS starts, with the old or the new version of byonas.
Press the same update button again: byonas first has dpkg finish what was left half done. If the
page does not come up:

```
sudo dpkg --configure -a
sudo apt-get -f install
```

If that says byonas has to be reinstalled, download the package of the
[last release](https://github.com/gsid-nl/byonas/releases) and install it with
`sudo apt-get install ./byonas_VERSION_amd64.deb`. Your settings stay.

## An update fails

byonas goes on running, and the page shows what apt said. Press the button again when the cause is
gone, such as a full disk or no internet. If the package itself is at fault, the next release
installs over it.

## byonas itself crashes

Shares, apps and VPN do not depend on byonas and go on. systemd starts byonasd again within a few
seconds. What it was doing is done or not done, so look at the page again before you repeat it. A
network change you had not confirmed is still taken back on time, and you can still confirm it.

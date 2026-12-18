# When something breaks

What byonas does when a disk, the power or an update fails, and how you get the NAS going again.
Each case here was tried on a virtual machine: disks pulled out, pools filled to the last byte, the
plug pulled, byonasd killed halfway. What a test cannot copy is a disk that dies slowly; for that
there are the SMART checks and the scrubs.

Commands below are for a shell on the NAS, over ssh or with a keyboard and a screen, as a user who
may use `sudo`.

## A disk fails

**In a mirror or RAID-Z.** Shares and apps go on. The overview says the pool is DEGRADED, and a mail
goes out when mail is set up. Disks shows every disk with its maker, model and serial number, so you
pull out the right one; a disk that is gone gets a card of its own there, with the model and serial
number byonas saw while it was connected. Check the cable first: when the disk comes back, ZFS
brings it up to date by itself, and Clear errors on Storage makes it forget the errors it counted.

Replace on the disk's card on Disks then goes through the steps as they happen in the machine:

1. **Take it out of the pool.** ZFS stops using it, and the pool goes on with its other disks. From
   here until the new disk is filled, the pool has one disk less to fall back on. Undo puts it back.
   A disk that failed is out of the pool already.
2. **Take it out of the NAS.** The card names it by model and serial number, the ones on its label.
   A NAS that cannot swap disks while it runs is shut down first (System, Power) and started again
   with the new disk in. The page sees by itself that the disk is gone, also after a restart.
3. **Put the new disk in**, at least as large as the old one. The page sees it by itself. A disk that
   still holds an old pool or file system is erased on its own card first.
4. **Add it to the pool.** Choose it and type its name to confirm. ZFS copies onto it what belongs
   there (a resilver); the card shows how far it is, and the pool stays in use meanwhile.

The same replaces a disk that still works, such as one with SMART warnings or one you swap for a
bigger one. A disk whose pool keeps no other copy of it (a pool of one disk, or a stripe) cannot come
out first: there the new disk goes in next to it, and the old one comes out when the copying is done.
The same by hand:

```
zpool status tank                                  # the name of the old disk
sudo zpool offline tank OLD                        # then take it out, put the new one in
ls -l /dev/disk/by-id                              # the name of the new one
sudo zpool replace tank OLD /dev/disk/by-id/NEW
```

**A cache or spare disk.** The same steps, but there is nothing to copy: step 1 takes it out of the
pool altogether, and step 4 adds the new one as cache or spare. A lost cache disk costs no data, only
speed. A new spare must be as large as the largest disk it may stand in for. A spare that already
stands in for a failed disk is not replaced: replace the failed disk, and the spare waits again. ZFS
leaves its label on the old disk: erase it on Disks to use it again. By hand:

```
sudo zpool remove tank OLD
sudo zpool add tank cache /dev/disk/by-id/NEW      # or: spare
```

**The only disk of a pool, or more disks than its layout can miss.** ZFS stops the pool: it is
SUSPENDED. Programs that use it hang until it is back, byonas itself and the other pools go on.
byonas refuses a scrub or a change of that pool, because those would hang too. Storage lists the
disks the pool misses and which of them are connected again. Connect them all, then press Resume
pool. That runs `zpool clear tank`, and the pool goes on where it was.

If ZFS still waits for a disk, byonas stops waiting after 20 seconds and says so; ZFS keeps trying in
the background, and a second press waits for that. Then restart the NAS with the disks connected. A
file that was being written at that moment can be damaged: the overview then speaks of permanent
data errors, and `sudo zpool status -v tank` names the file. Put it back from a snapshot or a
backup, and run a scrub.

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

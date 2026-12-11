Notes (not published): first post of the series, about the switch on 2026-12-10. Sources:
develop/infra/nas/plan-debian13.md and the scripts in develop/infra/nas/stick. Code blocks with a language
(```bash) become highlighted blocks on the site via md2ceems.py. About 1100 words.

---

# From TrueNAS to plain Debian, without a screen

Our NAS at home ran TrueNAS for years: six 4 TB drives in RAIDZ1, an NVMe drive for apps, and nine apps on top, from Plex and Jellyfin to the DNS server for the whole house. It worked, but it felt more and more like an appliance you work around rather than a computer you run. The apps are Docker Compose underneath, except TrueNAS writes those compose files itself and wraps its own layer around them. As soon as you want something the menus don't offer, you are fighting the system.

So we wanted plain Debian 13: ZFS, Docker Compose and nothing we didn't choose ourselves. There was one problem. The NAS has no monitor, no keyboard and no mouse, and the motherboard has no IPMI or any other management port. We also wanted to keep the case closed. Everything had to happen over the network, and one mistake in the boot path could leave the NAS unreachable.

## What had to stay the same

The most important insight came before we started: the apps keep all their settings as long as four things don't change. The same IP address, the same ports, the same paths inside the containers and the same user (uid and gid 568). All app data lives on the ZFS pools, not in the containers. Debian 13 ships OpenZFS 2.3, the same version as TrueNAS, so the pools come along without an upgrade. That last part matters: as long as you never run zpool upgrade, you can always go back.

## First attempt: running the installer blind

The obvious route was to start the Debian installer once through a UEFI boot entry and hope that, with a preseeded answer file, it would do its job on its own. It didn't: the installer never got onto the network, and without a screen there is no way to see why. Only after a few hard power cycles did TrueNAS come back. Network boot was out too, because it is disabled in the BIOS, and you can only reach the BIOS with a screen.

Lesson one: you try something blind in the boot path of a headless machine once. After that you find a route where the firmware doesn't need to know anything.

## The route that worked

The idea: let TrueNAS boot as it always does, and jump from the running system into Debian. Linux can do that with kexec: you load a new kernel into memory and start it directly, without going through the firmware and without touching the boot order. If it goes wrong, a power cycle brings TrueNAS back.

1. **Build a complete Debian image, not an installer.** On the workstation, a script uses debootstrap in a container to build a ready-to-run Debian 13: kernel, ZFS, Docker, SSH with our key, networking via DHCP on the NAS's MAC address. The SSH host keys and the ZFS hostid from TrueNAS go in as well, so SSH doesn't complain about a different server and ZFS sees the pools as belonging to the same machine. The bootloader only goes on the removable-media path; the firmware's boot variables stay untouched.
2. **Test it in a virtual machine first.** The image boots in QEMU with UEFI before it ever goes near the NAS.
3. **Write it to a USB stick and verify.** After writing, the script compares the stick byte for byte with the image.
4. **Jump from TrueNAS to the stick.** Load the kernel and initramfs from the stick with kexec and start them. Half a minute later Debian was running, on the same NAS, with the drives attached as before.

```bash
mount /dev/disk/by-uuid/<stick-root> /mnt/stick
kexec -l /mnt/stick/boot/vmlinuz --initrd=/mnt/stick/boot/initrd.img \
      --append="root=UUID=<stick-root> ro"
systemctl kexec
```

5. **Import the pools.** Here came the first surprise: the datasets' mountpoints are relative, and TrueNAS imports its pools with an altroot of /mnt. Debian has to do exactly the same, or everything ends up in the wrong place. A small systemd service now does this at boot, and Docker and NFS wait for it.

```bash
zpool import -N -R /mnt storage
zpool import -N -R /mnt apps
zfs mount -a
```

6. **Move the apps over.** A script turns the compose files TrueNAS generates into ordinary compose files: without the helper container that sets permissions, with the same images, ports and paths.
7. **Move to the internal NVMe.** Running from a stick is not where you want to end up. The old TrueNAS boot partition became ext4 and got a copy of the system. Debian's bootloader went to exactly the path the existing boot entry in the firmware already pointed to, so nothing in the firmware had to change. Before the real reboot, we booted the NVMe in QEMU on the NAS itself, using that exact boot path.

```bash
grub-install --target=x86_64-efi --efi-directory=/boot/efi \
    --bootloader-id=debian --uefi-secure-boot --no-nvram
```

Then one real reboot, and the NAS came back on Debian.

## What went wrong

There is no such thing as a migration without bumps, and the bumps are the most useful part.

- **The first USB stick overheated.** A tiny stick under constant load while packages were being installed started throwing I/O errors. The fix: put every package in the image up front, so nothing has to be installed on the NAS, and use a stick with better cooling.
- **An interrupted write, hidden by a repair.** A write to a stick was cut off halfway, and a filesystem check with automatic repair then made the filesystem "clean" again. That is exactly what hides a broken copy. Since then: compare byte for byte after every write, and only ever run the check read-only.
- **Docker published no ports.** Two causes at once: the iptables package was missing from the minimal image, and the network configuration matched every Ethernet interface, including Docker's virtual ones. It now matches only the real network card.
- **Permissions on new volumes.** TrueNAS used a helper container to set the owner of new Docker volumes. Without it they belonged to root, and Jellyfin refused to start until its transcode volume had the right owner.
- **A DNS loop.** The NAS asked the router for DNS, and the router forwards everything to the DNS server running on the NAS itself. Fine while that server is up, not so fine while pulling a new image for it. The NAS now uses public resolvers itself.

## The result

The NAS runs Debian 13 from the internal NVMe. All ten containers are healthy, the GPU handles transcoding for Plex and Jellyfin, NFS works, and the Google Drive sync, the monthly scrubs and the nightly SMART tests have become systemd timers. Should we ever need it, there is a full copy of the old TrueNAS boot drive on the pool.

What's missing is a pleasant way to manage it all. Cockpit works, but it is very basic, and ZFS, apps and shares are spread over separate plugins and tools. That's what we are starting on now: byonas, Build Your Own NAS. An open source control panel for a NAS on plain Debian, which takes over nothing Debian already does well. In the next post: what byonas should become, and what it deliberately won't be.

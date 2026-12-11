#!/bin/sh
# The pools of the byonas development VM: made on the first boot, imported on
# every boot after. Installed as /usr/local/sbin/byonas-devpool; dev-vm.sh
# deploy brings it up to date. Nothing here touches real data:
#   devpool  raidz1 of four 2 GiB files, with two datasets and a snapshot;
#   tank     a mirror of the two virtual SATA disks, with the first virtual
#            NVMe disk as cache. The second NVMe disk stays unused, as a
#            disk that is in no pool.
set -eu

dir=/var/lib/devpool
if ! zpool list devpool >/dev/null 2>&1; then
	if [ -f "$dir/disk1" ]; then
		zpool import -d "$dir" devpool
	else
		mkdir -p "$dir"
		for i in 1 2 3 4; do truncate -s 2G "$dir/disk$i"; done
		zpool create -o ashift=12 devpool raidz1 "$dir/disk1" "$dir/disk2" "$dir/disk3" "$dir/disk4"
		zfs create devpool/media
		zfs create devpool/photos
		zfs snapshot devpool/photos@first
	fi
fi

id=/dev/disk/by-id
if [ -e "$id/ata-QEMU_HARDDISK_BYOSATA1" ] && ! zpool list tank >/dev/null 2>&1; then
	if ! zpool import tank 2>/dev/null; then
		zpool create -o ashift=12 tank \
			mirror "$id/ata-QEMU_HARDDISK_BYOSATA1" "$id/ata-QEMU_HARDDISK_BYOSATA2" \
			cache "$id/nvme-QEMU_NVMe_Ctrl_BYONVME1"
		zfs create tank/backups
	fi
fi

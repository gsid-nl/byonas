#!/bin/sh
# A Debian 13 VM for developing byonas, with ZFS pools on files and on four
# virtual disks (two SATA, two NVMe, with SMART), so that destroying a dataset
# or rolling back a snapshot never touches real data.
#
#   scripts/dev-vm.sh create    download Debian 13, build the VM, wait until the pool is up
#   scripts/dev-vm.sh start     start it again (after stop or a host reboot)
#   scripts/dev-vm.sh wait      wait until SSH answers and the pool is imported
#   scripts/dev-vm.sh deploy [deb]  make deb (or take this one), install it in the VM
#   scripts/dev-vm.sh ssh [cmd] log in (user dev, passwordless sudo; set its
#                               byonas password with: ssh sudo passwd dev)
#   scripts/dev-vm.sh status    running or not, and the pool
#   scripts/dev-vm.sh stop      shut it down
#   scripts/dev-vm.sh destroy   stop and delete the VM (the downloaded image stays)
#
# Needs qemu-system-x86_64, qemu-img, genisoimage, ssh and access to /dev/kvm;
# for BYONAS_VM_ARCH=arm64 qemu-system-aarch64 and qemu-efi-aarch64 instead
# of KVM. deploy builds the .deb for this machine; deploy FILE installs that
# .deb instead, such as an arm64 one from the release workflow's artifacts.
# Plain QEMU with user networking: no libvirt, no root. The VM is only
# reachable from this machine: SSH on 127.0.0.1:$SSH_PORT, and byonas-web
# (its port 8443) on https://localhost:$WEB_PORT while the VM runs.
set -eu

# BYONAS_VM_ARCH=arm64 makes a second VM, emulated (no KVM for ARM on a PC,
# so it is slow), with its own folder and ports: for byonas on ARM, such as
# a Raspberry Pi.
ARCH=${BYONAS_VM_ARCH:-amd64}
case $ARCH in
amd64) suffix= ssh_port=2299 web_port=8091 ;;
arm64) suffix=-arm64 ssh_port=2298 web_port=8092 ;;
*)
	echo "dev-vm: BYONAS_VM_ARCH is amd64 or arm64" >&2
	exit 1
	;;
esac
VM_DIR=${BYONAS_VM_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/byonas-dev-vm$suffix}
CACHE_DIR=${XDG_CACHE_HOME:-$HOME/.cache}/byonas
SSH_PORT=${BYONAS_VM_SSH_PORT:-$ssh_port}
WEB_PORT=${BYONAS_VM_WEB_PORT:-$web_port}
MEMORY=${BYONAS_VM_MEMORY:-3072}
CPUS=${BYONAS_VM_CPUS:-4}

IMAGE_URL=https://cloud.debian.org/images/cloud/trixie/latest
IMAGE=debian-13-genericcloud-$ARCH.qcow2
REPO=$(cd "$(dirname "$0")/.." && pwd)

die() {
	echo "dev-vm: $*" >&2
	exit 1
}

vm_ssh() {
	ssh -i "$VM_DIR/id_ed25519" -p "$SSH_PORT" \
		-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
		-o ConnectTimeout=5 $SSH_TTY_FLAG dev@127.0.0.1 "$@"
}
SSH_TTY_FLAG=

running() {
	[ -f "$VM_DIR/qemu.pid" ] && kill -0 "$(cat "$VM_DIR/qemu.pid")" 2>/dev/null
}

fetch_image() {
	mkdir -p "$CACHE_DIR"
	if [ ! -f "$CACHE_DIR/$IMAGE" ]; then
		echo "Downloading $IMAGE (about 400 MB)"
		curl -fL --progress-bar -o "$CACHE_DIR/$IMAGE.part" "$IMAGE_URL/$IMAGE"
		mv "$CACHE_DIR/$IMAGE.part" "$CACHE_DIR/$IMAGE"
	fi
	echo "Checking the image against Debian's SHA512SUMS"
	sum=$(curl -fsSL "$IMAGE_URL/SHA512SUMS" | awk -v f="$IMAGE" '$2 == f {print $1}')
	[ -n "$sum" ] || die "no checksum for $IMAGE in SHA512SUMS"
	if ! echo "$sum  $CACHE_DIR/$IMAGE" | sha512sum -c --quiet -; then
		# latest/ moves on; a cached image from an older build no longer matches.
		rm -f "$CACHE_DIR/$IMAGE"
		die "checksum mismatch: the cached image is removed, run create again"
	fi
}

write_seed() {
	key=$(cat "$VM_DIR/id_ed25519.pub")
	cat >"$VM_DIR/meta-data" <<EOF
instance-id: byonas-dev
local-hostname: byonas-dev
EOF
	cat >"$VM_DIR/user-data" <<EOF
#cloud-config
users:
  - name: dev
    groups: [sudo]
    sudo: "ALL=(ALL) NOPASSWD:ALL"
    shell: /bin/bash
    lock_passwd: true
    ssh_authorized_keys:
      - $key
write_files:
  - path: /usr/local/sbin/byonas-provision
    permissions: "0755"
    content: |
      #!/bin/sh
      # First boot: contrib for ZFS, upgrade, ZFS through DKMS. cloud-init
      # reboots afterwards, into the kernel the module was built for.
      set -eux
      export DEBIAN_FRONTEND=noninteractive
      if [ -f /etc/apt/sources.list.d/debian.sources ]; then
        sed -i 's/^Components: main\$/Components: main contrib/' /etc/apt/sources.list.d/debian.sources
      else
        sed -i 's/ main\$/ main contrib/' /etc/apt/sources.list
      fi
      apt-get update
      apt-get -y full-upgrade
      apt-get -y install linux-headers-cloud-\$(dpkg --print-architecture) zfs-dkms zfsutils-linux smartmontools docker.io docker-compose nfs-kernel-server samba samba-vfs-modules msmtp-mta bsd-mailx
      systemctl enable byonas-devpool.service
  - path: /usr/local/sbin/byonas-devpool
    permissions: "0755"
    content: |
$(sed 's/^/      /' "$REPO/scripts/dev-vm-pools.sh")
  - path: /etc/systemd/system/byonas-devpool.service
    content: |
      [Unit]
      Description=byonas development pools
      After=zfs-import.target
      Before=byonasd.service
      [Service]
      Type=oneshot
      RemainAfterExit=yes
      ExecStart=/usr/local/sbin/byonas-devpool
      [Install]
      WantedBy=multi-user.target
runcmd:
  - [/usr/local/sbin/byonas-provision]
power_state:
  mode: reboot
  message: rebooting into the upgraded kernel
  condition: true
EOF
	genisoimage -quiet -output "$VM_DIR/seed.iso" -volid cidata -joliet -rock \
		"$VM_DIR/user-data" "$VM_DIR/meta-data"
}

cmd_create() {
	[ ! -e "$VM_DIR/disk.qcow2" ] || die "$VM_DIR already holds a VM; destroy it first"
	[ "$ARCH" != amd64 ] || [ -w /dev/kvm ] || die "no write access to /dev/kvm"
	fetch_image
	mkdir -p "$VM_DIR"
	ssh-keygen -q -t ed25519 -N '' -C byonas-dev -f "$VM_DIR/id_ed25519"
	qemu-img create -q -f qcow2 -F qcow2 -b "$CACHE_DIR/$IMAGE" "$VM_DIR/disk.qcow2" 20G
	write_seed
	cmd_start
	if [ "$ARCH" = amd64 ]; then
		echo "First boot installs ZFS through DKMS and reboots: about 10 minutes."
	else
		echo "First boot installs ZFS through DKMS and reboots: emulated, about an hour."
	fi
	cmd_wait
}

cmd_start() {
	running && die "already running"
	[ -f "$VM_DIR/disk.qcow2" ] || die "no VM yet; run create"
	# Four empty disks besides the system disk, for pools on real block
	# devices and for SMART: two SATA, two NVMe. Besides the network SSH
	# and byonas-web come in on, two more NICs (MAC ...:57 and ...:58) that
	# no config names: byonas can change their network without cutting
	# the connection to the VM.
	for d in sata1 sata2 nvme1 nvme2; do
		[ -f "$VM_DIR/$d.qcow2" ] || qemu-img create -q -f qcow2 "$VM_DIR/$d.qcow2" 2G
	done
	if [ "$ARCH" = amd64 ]; then
		set -- qemu-system-x86_64 -name byonas-dev -machine q35,accel=kvm -cpu host
		sata=ide
	else
		# UEFI, with its variables in the VM's folder; SATA on an AHCI
		# controller, as virt has no IDE.
		[ -f "$VM_DIR/efivars.fd" ] || cp /usr/share/AAVMF/AAVMF_VARS.fd "$VM_DIR/efivars.fd"
		set -- qemu-system-aarch64 -name byonas-dev-arm64 -machine virt -accel tcg,thread=multi -cpu max \
			-drive if=pflash,format=raw,readonly=on,file=/usr/share/AAVMF/AAVMF_CODE.fd \
			-drive if=pflash,format=raw,file="$VM_DIR/efivars.fd" \
			-device ich9-ahci,id=ahci
		sata=ahci
	fi
	"$@" -smp "$CPUS" -m "$MEMORY" \
		-drive file="$VM_DIR/disk.qcow2",if=none,id=system,discard=unmap \
		-device virtio-blk-pci,drive=system,bootindex=0 \
		-drive file="$VM_DIR/seed.iso",if=none,id=seed,format=raw,readonly=on -device virtio-blk-pci,drive=seed \
		-drive file="$VM_DIR/sata1.qcow2",if=none,id=sata1 -device ide-hd,drive=sata1,bus=$sata.0,serial=BYOSATA1 \
		-drive file="$VM_DIR/sata2.qcow2",if=none,id=sata2 -device ide-hd,drive=sata2,bus=$sata.1,serial=BYOSATA2 \
		-drive file="$VM_DIR/nvme1.qcow2",if=none,id=nvme1 -device nvme,drive=nvme1,serial=BYONVME1 \
		-drive file="$VM_DIR/nvme2.qcow2",if=none,id=nvme2 -device nvme,drive=nvme2,serial=BYONVME2 \
		-netdev user,id=net0,hostfwd=tcp:127.0.0.1:"$SSH_PORT"-:22,hostfwd=tcp:127.0.0.1:"$WEB_PORT"-:8443 \
		-device virtio-net-pci,netdev=net0 \
		-netdev user,id=net1,net=10.0.3.0/24 -device virtio-net-pci,netdev=net1,mac=52:54:00:12:34:57 \
		-netdev user,id=net2,net=10.0.4.0/24 -device virtio-net-pci,netdev=net2,mac=52:54:00:12:34:58 \
		-display none -serial file:"$VM_DIR/console.log" \
		-daemonize -pidfile "$VM_DIR/qemu.pid"
	echo "Started; console output in $VM_DIR/console.log"
}

cmd_wait() {
	# 20 minutes: a first boot with a slow mirror takes a while; emulated
	# ARM, two hours.
	limit=120
	[ "$ARCH" = amd64 ] || limit=720
	i=0
	until vm_ssh 'zpool list -H -o name devpool' >/dev/null 2>&1; do
		running || die "the VM stopped; see $VM_DIR/console.log"
		i=$((i + 1))
		[ "$i" -le "$limit" ] || die "no pool after $((limit / 6)) minutes; see $VM_DIR/console.log, or ssh in and read /var/log/cloud-init-output.log"
		sleep 10
	done
	vm_ssh 'zpool list devpool; zfs list -r -t all devpool'
}

cmd_deploy() {
	running || die "not running"
	if [ -n "${1:-}" ]; then
		deb=$1
	else
		make -C "$REPO" deb
		deb=$(ls -t "$REPO"/build/byonas_*.deb | head -n1)
	fi
	scp -i "$VM_DIR/id_ed25519" -P "$SSH_PORT" \
		-o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR \
		"$deb" dev@127.0.0.1:/tmp/
	vm_ssh "sudo DEBIAN_FRONTEND=noninteractive apt-get install -y -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold --reinstall /tmp/$(basename "$deb") && systemctl --no-pager status byonasd byonas-web | grep -E '^[^ ]|Active:'"
	# The pool script, so a VM made before a change to it catches up.
	vm_ssh 'sudo tee /usr/local/sbin/byonas-devpool >/dev/null && sudo /usr/local/sbin/byonas-devpool' <"$REPO/scripts/dev-vm-pools.sh"
}

cmd_status() {
	if ! running; then
		echo "stopped"
		return
	fi
	echo "running: byonas on https://localhost:$WEB_PORT, ssh on 127.0.0.1:$SSH_PORT"
	vm_ssh 'zpool list devpool' 2>/dev/null || echo "pool not (yet) available"
}

cmd_stop() {
	running || {
		echo "not running"
		return
	}
	vm_ssh 'sudo systemctl poweroff --no-block' 2>/dev/null || kill "$(cat "$VM_DIR/qemu.pid")"
}

cmd_destroy() {
	if running; then kill "$(cat "$VM_DIR/qemu.pid")"; fi
	rm -rf "$VM_DIR"
	echo "Removed $VM_DIR"
}

case ${1:-} in
create | start | wait | deploy | status | stop | destroy)
	c=$1
	shift
	"cmd_$c" "$@"
	;;
ssh)
	shift
	running || die "not running"
	# A terminal for interactive commands (sudo passwd dev).
	if [ -t 0 ]; then SSH_TTY_FLAG=-t; fi
	vm_ssh "$@"
	;;
*)
	sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//'
	exit 2
	;;
esac

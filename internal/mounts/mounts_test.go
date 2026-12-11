package mounts

import (
	"reflect"
	"testing"
)

const sample = `22 1 259:2 / / rw,relatime shared:1 - ext4 /dev/nvme0n1p2 rw,errors=remount-ro
23 22 0:5 / /dev rw,nosuid shared:2 - devtmpfs udev rw,size=8000000k
24 22 0:22 / /run rw,nosuid,nodev shared:5 - tmpfs tmpfs rw,size=1600000k
30 22 9:0 / /srv/data rw,relatime shared:10 - xfs /dev/md0 rw,attr2,inode64
31 22 9:0 /media /srv/data/media/bind rw,relatime shared:10 - xfs /dev/md0 rw,attr2,inode64
32 22 0:45 / /mnt/storage rw,noatime shared:11 - zfs storage rw,xattr
33 22 0:46 / /var/lib/docker/overlay2/x/merged rw - overlay overlay rw,lowerdir=/a
34 22 8:17 / /mnt/my\040disk rw,relatime shared:12 - ext4 /dev/sdb1 rw
`

func TestParseMountinfo(t *testing.T) {
	got, err := parseMountinfo(sample)
	if err != nil {
		t.Fatal(err)
	}
	want := []Filesystem{
		{Mount: "/", Device: "/dev/nvme0n1p2", Type: "ext4"},
		{Mount: "/mnt/my disk", Device: "/dev/sdb1", Type: "ext4"},
		{Mount: "/srv/data", Device: "/dev/md0", Type: "xfs"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestParseMountinfoGarbage(t *testing.T) {
	if _, err := parseMountinfo("not a mountinfo line\n"); err == nil {
		t.Fatal("no error for a line without separator")
	}
}

package zfs

import "testing"

func TestLayout(t *testing.T) {
	disk := func(n string) Vdev { return Vdev{Name: n, Type: "disk"} }
	file := func(n string) Vdev { return Vdev{Name: n, Type: "file"} }
	mirror := func(name string, c ...Vdev) Vdev { return Vdev{Name: name, Type: "mirror", Children: c} }
	raidz := func(name string, c ...Vdev) Vdev { return Vdev{Name: name, Type: "raidz", Children: c} }
	group := func(t string, c ...Vdev) Vdev { return Vdev{Name: t, Type: t, Children: c} }

	cases := []struct {
		name  string
		vdevs []Vdev
		want  string
	}{
		{"single disk", []Vdev{disk("a")}, "1 disk without redundancy: if it fails, the pool is lost."},
		{"stripe", []Vdev{disk("a"), disk("b")}, "2 disks without redundancy: if any one fails, the pool is lost."},
		{"mirror", []Vdev{mirror("mirror-0", disk("a"), disk("b"))}, "A mirror of 2 disks: 1 may fail."},
		{"raidz1 of files", []Vdev{raidz("raidz1-0", file("1"), file("2"), file("3"), file("4"))},
			"A RAID-Z1 of 4 files: any 1 may fail, the space of 3 is usable. " + FilesWarning},
		{"raidz2", []Vdev{raidz("raidz2-0", disk("a"), disk("b"), disk("c"), disk("d"), disk("e"), disk("f"))},
			"A RAID-Z2 of 6 disks: any 2 may fail, the space of 4 is usable."},
		{"two mirrors", []Vdev{mirror("mirror-0", disk("a"), disk("b")), mirror("mirror-1", disk("c"), disk("d"))},
			"2 mirrors of 2 disks each: 1 per mirror may fail."},
		{"mixed", []Vdev{mirror("mirror-0", disk("a"), disk("b")), disk("c")},
			"A mirror of 2 disks: 1 may fail; 1 disk without redundancy. Data is spread over all of them, so the weakest decides."},
		{"mirror with cache and spares", []Vdev{mirror("mirror-0", disk("a"), disk("b")), group("cache", disk("c")), group("spares", disk("d"), disk("e"))},
			"A mirror of 2 disks: 1 may fail. Plus 1 cache device and 2 spares."},
		{"empty", nil, ""},
	}
	for _, c := range cases {
		if got := Layout(c.vdevs); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

package mdraid

import (
	"reflect"
	"testing"
)

const sample = `Personalities : [raid1] [raid6] [raid5] [raid4] [raid0]
md0 : active raid1 sdb1[1] sda1[0]
      976630464 blocks super 1.2 [2/2] [UU]
      bitmap: 0/8 pages [0KB], 65536KB chunk

md1 : active raid5 sdc1[3] sdd1[1] sde1[0](F)
      1953260544 blocks super 1.2 level 5, 512k chunk, algorithm 2 [3/2] [UU_]
      [==>..................]  recovery = 12.6% (123456/976630272) finish=80.1min speed=180000K/sec

md2 : active raid0 sdf1[1] sdg1[0]
      1953260544 blocks super 1.2 512k chunks

md3 : active raid1 sdh1[1] sdi1[0]
      976630464 blocks super 1.2 [2/2] [UU]
      [=>...................]  check =  7.5% (73247232/976630464) finish=95.0min speed=158000K/sec

md127 : inactive sdj[0](S)
      976630464 blocks super 1.2

unused devices: <none>
`

func TestParseMdstat(t *testing.T) {
	want := []Array{
		{Name: "md0", Level: "raid1", Active: true, Disks: 2, Working: 2},
		{Name: "md1", Level: "raid5", Active: true, Disks: 3, Working: 2, Failed: 1, Sync: "recovery", Progress: 12.6},
		{Name: "md2", Level: "raid0", Active: true},
		{Name: "md3", Level: "raid1", Active: true, Disks: 2, Working: 2, Sync: "check", Progress: 7.5},
		{Name: "md127", Active: false},
	}
	got := parseMdstat(sample)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
	if !got[1].Degraded() || got[0].Degraded() || got[2].Degraded() {
		t.Fatal("Degraded() wrong")
	}
}

func TestParseMdstatNoArrays(t *testing.T) {
	got := parseMdstat("Personalities : \nunused devices: <none>\n")
	if got == nil || len(got) != 0 {
		t.Fatalf("got %+v, want an empty list", got)
	}
}

package hardware

import (
	"context"
	"math"
	"testing"
	"time"
)

func TestDiskActivity(t *testing.T) {
	root := t.TempDir()
	// sda has a partition, the pool's volume zd0 and the optical drive do
	// not count.
	write(t, root, map[string]string{
		"proc/stat":                      "cpu  100 0 100 700 100 0 0 0 0 0\n",
		"sys/block/sda/device/model":     "WD40EFPX\n",
		"sys/block/nvme0n1/device/model": "KC3000\n",
		"sys/block/sr0/device/model":     "DVD\n",
		"sys/block/zd0/size":             "1\n",
		"proc/pressure/io":               "some avg10=0.00 avg60=0.00 avg300=0.00 total=1000000\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n",
		"proc/diskstats": "   8       0 sda 100 0 2000 500 10 0 1000 100 0 400 600 0 0 0 0 0 0\n" +
			"   8       1 sda1 100 0 2000 500 10 0 1000 100 0 400 600 0 0 0 0 0 0\n" +
			" 259       0 nvme0n1 5 0 100 1 5 0 100 1 0 10 2 0 0 0 0 0 0\n" +
			"  11       0 sr0 5 0 100 1 5 0 100 1 0 10 2\n" +
			" 230       0 zd0 5 0 100 1 5 0 100 1 0 10 2\n",
	})
	now := time.Unix(1_800_000_000, 0)
	r := &Reader{Root: root, run: noRun, now: func() time.Time { return now }}
	r.Sample()
	if a := r.Activity(); len(a.Disks) != 0 || a.Waiting != nil || r.Read(context.Background()).Disks != nil {
		t.Errorf("after one sample: %+v", a)
	}

	// 5 s later: sda was busy for 4 s with 50 requests of 90 ms, the NVMe
	// did nothing, programs waited for 3 s.
	now = now.Add(5 * time.Second)
	write(t, root, map[string]string{
		"proc/pressure/io": "some avg10=0.00 avg60=0.00 avg300=0.00 total=4000000\n",
		"proc/diskstats": "   8       0 sda 140 0 22000 4500 20 0 11000 600 0 4400 9000 0 0 0 0 0 0\n" +
			" 259       0 nvme0n1 5 0 100 1 5 0 100 1 0 10 2 0 0 0 0 0 0\n",
	})
	r.Sample()
	a := r.Activity()
	if len(a.Disks) != 2 || a.Waiting == nil || *a.Waiting != 60 {
		t.Fatalf("activity %+v", a)
	}
	if d := a.Disks[0]; d.Name != "nvme0n1" || d.Busy != 0 || d.Read != 0 || d.Write != 0 || d.Wait != nil {
		t.Errorf("idle disk %+v", d)
	}
	if d := a.Disks[1]; d.Name != "sda" || d.Busy != 80 || d.Read != 2_048_000 || d.Write != 1_024_000 || d.Wait == nil || *d.Wait != 90 {
		t.Errorf("busy disk %+v", d)
	}
	if i := r.Read(context.Background()); i.Disks == nil || len(i.Disks.Disks) != 2 {
		t.Errorf("info %+v", i.Disks)
	}
	h := r.History("hour").Disks
	if h == nil || len(h.Busiest) != 2 || h.Busiest[0] != nil || *h.Busiest[1] != 80 || *h.Waiting[1] != 60 || *h.Read[1] != 2_048_000 || *h.Write[1] != 1_024_000 {
		t.Errorf("history %+v", h)
	}

	// A disk plugged in again counts from zero: it sits out one sample.
	now = now.Add(5 * time.Second)
	write(t, root, map[string]string{"proc/diskstats": "   8       0 sda 1 0 8 1 0 0 0 0 0 1 1 0 0 0 0 0 0\n"})
	r.Sample()
	if a := r.Activity(); len(a.Disks) != 0 {
		t.Errorf("after a reset: %+v", a)
	}
}

func TestDiskHistory(t *testing.T) {
	nan := math.NaN()
	if d := diskHistory([]sample{{busiest: nan, waiting: 3, read: nan, write: nan}}); d != nil {
		t.Errorf("no disks: %+v", d)
	}
	// A kernel without pressure information.
	if d := diskHistory([]sample{{busiest: 5, waiting: nan}}); d == nil || d.Waiting != nil || *d.Busiest[0] != 5 {
		t.Errorf("no pressure: %+v", d)
	}
	s := average([]sample{{t: 60, busiest: nan, waiting: nan, read: nan, write: nan}, {t: 65, busiest: 40, waiting: 10, read: 100, write: 0}, {t: 70, busiest: 80, waiting: 30, read: 300, write: 0}})
	if s.busiest != 60 || s.waiting != 20 || s.read != 200 || s.write != 0 {
		t.Errorf("minute %+v", s)
	}
}

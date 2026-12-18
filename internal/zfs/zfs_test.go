package zfs

import (
	"reflect"
	"testing"
)

func TestParsePoolList(t *testing.T) {
	out := "storage\t23991808425984\t14010286043136\t9981522382848\tONLINE\toff\ton\toff\t-\n" +
		"apps\t496110190592\t104421883904\t391688306688\tDEGRADED\ton\toff\ton\t268435456\n"
	got, err := parsePoolList([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := []Pool{
		{Name: "storage", Size: 23991808425984, Alloc: 14010286043136, Free: 9981522382848, Health: "ONLINE", Autoexpand: true},
		{Name: "apps", Size: 496110190592, Alloc: 104421883904, Free: 391688306688, Health: "DEGRADED", Autotrim: true, Autoreplace: true, ExpandSize: 268435456},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestParsePoolListEmpty(t *testing.T) {
	for _, out := range []string{"", "no pools available\n"} {
		got, err := parsePoolList([]byte(out))
		if err != nil || got == nil || len(got) != 0 {
			t.Fatalf("%q: got %v, %v; want an empty list", out, got, err)
		}
	}
}

func TestParsePoolListRefusesGarbage(t *testing.T) {
	for _, out := range []string{
		"storage\t1\t2\tONLINE\toff\toff\toff\t-\n",
		"storage\t1\t2\t3.5\tONLINE\toff\toff\toff\t-\n",
		"storage\t-\t2\t3\tONLINE\toff\toff\toff\t-\n",
		"storage\t1\t2\t3\tONLINE\tyes\toff\toff\t-\n",
		"storage\t1\t2\t3\tONLINE\toff\toff\toff\t1.5\n",
	} {
		if _, err := parsePoolList([]byte(out)); err == nil {
			t.Fatalf("%q: no error", out)
		}
	}
}

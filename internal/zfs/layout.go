package zfs

import (
	"fmt"
	"strconv"
	"strings"
)

// Layout says in plain words what a pool is made of and how many disks may
// fail without losing data: "A mirror of 2 disks: 1 may fail."
func Layout(vdevs []Vdev) string {
	var data []Vdev
	var extras []string
	for _, v := range vdevs {
		switch v.Type {
		case "logs":
			extras = append(extras, count(leaves(v.Children), "log device"))
		case "cache":
			extras = append(extras, count(leaves(v.Children), "cache device"))
		case "spares":
			extras = append(extras, count(leaves(v.Children), "spare"))
		default:
			data = append(data, v)
		}
	}
	if len(data) == 0 {
		return ""
	}

	var s string
	switch kind, same := sameKind(data); {
	case same && kind == "single" && len(data) == 1:
		s = fmt.Sprintf("1 %s without redundancy: if it fails, the pool is lost.", unit(data))
	case same && kind == "single":
		s = fmt.Sprintf("%d %ss without redundancy: if any one fails, the pool is lost.", len(data), unit(data))
	case same && len(data) == 1:
		s = describe(data[0]) + "."
	case same:
		// Every group the same kind and size, the usual case.
		p := parity(data[0])
		s = fmt.Sprintf("%d %ss of %d %ss each: %d per %s may fail.", len(data), name(data[0]), len(data[0].Children), unit(data), p, name(data[0]))
		if !allSameWidth(data) {
			s = fmt.Sprintf("%d %ss: %d per %s may fail.", len(data), name(data[0]), p, name(data[0]))
		}
	default:
		parts := make([]string, len(data))
		for i, v := range data {
			parts[i] = describe(v)
		}
		s = strings.Join(parts, "; ") + ". Data is spread over all of them, so the weakest decides."
	}
	if len(extras) > 0 {
		s += " Plus " + strings.Join(extras, " and ") + "."
	}
	if OnFiles(vdevs) {
		s += " " + FilesWarning
	}
	return s
}

// FilesWarning explains a pool built on files.
const FilesWarning = "These are files, not disks: they all sit on the one disk that holds them, so this is a pool for testing, not for real data."

// OnFiles reports whether any member of the pool is a file instead of a disk.
func OnFiles(vdevs []Vdev) bool {
	for _, v := range leaves(vdevs) {
		if v.Type == "file" {
			return true
		}
	}
	return false
}

// describe is one group: "a RAID-Z1 of 4 disks: any 1 may fail".
func describe(v Vdev) string {
	if kind(v) == "single" {
		return "1 " + unit([]Vdev{v}) + " without redundancy"
	}
	n := len(v.Children)
	p := parity(v)
	if kind(v) == "mirror" {
		return fmt.Sprintf("A mirror of %d %ss: %d may fail", n, unit([]Vdev{v}), p)
	}
	return fmt.Sprintf("A %s of %d %ss: any %d may fail, the space of %d is usable", name(v), n, unit([]Vdev{v}), p, n-p)
}

// kind is mirror, raidz, draid or single (a disk or file on its own).
func kind(v Vdev) string {
	switch {
	case v.Type == "mirror":
		return "mirror"
	case strings.HasPrefix(v.Type, "raidz"):
		return "raidz"
	case strings.HasPrefix(v.Type, "draid"):
		return "draid"
	}
	return "single"
}

// parity is how many members of a group may fail.
func parity(v Vdev) int {
	switch kind(v) {
	case "mirror":
		return len(v.Children) - 1
	case "raidz", "draid":
		// Named raidz1-0, raidz2-0, draid2:4d:6c:0s-0.
		digits := strings.TrimLeft(v.Name, "abcdefghijklmnopqrstuvwxyz")
		end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' })
		if end < 0 {
			end = len(digits)
		}
		if p, err := strconv.Atoi(digits[:end]); err == nil {
			return p
		}
		return 1
	}
	return 0
}

func name(v Vdev) string {
	switch kind(v) {
	case "mirror":
		return "mirror"
	case "raidz":
		return fmt.Sprintf("RAID-Z%d", parity(v))
	case "draid":
		return fmt.Sprintf("dRAID%d", parity(v))
	}
	return "disk"
}

func sameKind(vs []Vdev) (string, bool) {
	for _, v := range vs[1:] {
		if kind(v) != kind(vs[0]) || parity(v) != parity(vs[0]) {
			return "", false
		}
	}
	return kind(vs[0]), true
}

func allSameWidth(vs []Vdev) bool {
	for _, v := range vs[1:] {
		if len(v.Children) != len(vs[0].Children) {
			return false
		}
	}
	return true
}

// unit is "file" when every member is a file (a test pool), else "disk".
func unit(vs []Vdev) string {
	l := leaves(vs)
	for _, v := range l {
		if v.Type != "file" {
			return "disk"
		}
	}
	if len(l) == 0 {
		return "disk"
	}
	return "file"
}

func leaves(vs []Vdev) []Vdev {
	var out []Vdev
	for _, v := range vs {
		if len(v.Children) == 0 {
			out = append(out, v)
		} else {
			out = append(out, leaves(v.Children)...)
		}
	}
	return out
}

func count(vs []Vdev, what string) string {
	if len(vs) == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", len(vs), what)
}

package disks

import (
	"fmt"
	"strings"
)

// Hot is where a disk's temperature needs attention: spinning disks are
// rated to about 60 °C, SSDs and NVMe drives throttle from about 70-80 °C.
const (
	HotHDD = 60
	HotSSD = 75
)

// Check says what about the disks needs attention, and what is good to know.
func Check(disks []Disk) (attention, notes []string) {
	noSmartctl := false
	for _, d := range disks {
		s := d.SMART
		if s == nil {
			continue
		}
		if strings.Contains(s.Error, "smartctl is not installed") {
			noSmartctl = true
			continue
		}
		if !s.Available {
			continue
		}
		name := Label(d)
		if !s.Passed {
			attention = append(attention, fmt.Sprintf("Disk %s says it is about to fail. Copy what only it holds and replace it.", name))
		}
		for _, p := range s.Problems {
			attention = append(attention, fmt.Sprintf("Disk %s: %s.", name, p))
		}
		if t := s.LastTest; t != nil && !t.Passed && s.Testing == 0 {
			attention = append(attention, fmt.Sprintf("The last self-test of disk %s failed: %s.", name, t.Status))
		}
		hot := HotSSD
		if d.Rotational {
			hot = HotHDD
		}
		if s.Temperature >= hot {
			attention = append(attention, fmt.Sprintf("Disk %s is %d °C; above %d °C it wears faster. Check the cooling.", name, s.Temperature, hot))
		}
	}
	if noSmartctl {
		notes = append(notes, "smartmontools is not installed, so nothing reads the disks' own health reports (SMART).")
	}
	return attention, notes
}

// Label names a disk for people: "sda (WDC WD40EFRX, serial WD-1234)".
func Label(d Disk) string {
	var about []string
	if d.Model != "" {
		about = append(about, d.Model)
	}
	if d.Serial != "" {
		about = append(about, "serial "+d.Serial)
	}
	if len(about) == 0 {
		return d.Name
	}
	return d.Name + " (" + strings.Join(about, ", ") + ")"
}

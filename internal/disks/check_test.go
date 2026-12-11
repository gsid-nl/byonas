package disks

import (
	"strings"
	"testing"
)

func TestCheck(t *testing.T) {
	healthy := &SMART{Available: true, Passed: true, Temperature: 35, Problems: []string{}}
	cases := []struct {
		name      string
		disk      Disk
		attention string // part of the only message; "" for none
		note      string
	}{
		{"healthy", Disk{Name: "sda", SMART: healthy}, "", ""},
		{"failing", Disk{Name: "sda", Model: "WDC", Serial: "W1", SMART: &SMART{Available: true}}, "sda (WDC, serial W1) says it is about to fail", ""},
		{"problem", Disk{Name: "sda", SMART: &SMART{Available: true, Passed: true, Problems: []string{"12 reallocated sectors"}}}, "Disk sda: 12 reallocated sectors.", ""},
		{"test failed", Disk{Name: "sda", SMART: &SMART{Available: true, Passed: true, LastTest: &SelfTest{Status: "read failure"}}}, "last self-test of disk sda failed: read failure", ""},
		{"test failed, new one running", Disk{Name: "sda", SMART: &SMART{Available: true, Passed: true, Testing: 50, LastTest: &SelfTest{Status: "read failure"}}}, "", ""},
		{"hot hdd", Disk{Name: "sda", Rotational: true, SMART: &SMART{Available: true, Passed: true, Temperature: 61}}, "sda is 61 °C", ""},
		{"warm ssd", Disk{Name: "nvme0n1", SMART: &SMART{Available: true, Passed: true, Temperature: 61}}, "", ""},
		{"no smart", Disk{Name: "vda", SMART: &SMART{Error: "Unable to detect device type"}}, "", ""},
		{"no smartctl", Disk{Name: "sda", SMART: &SMART{Error: "smartctl is not installed"}}, "", "smartmontools is not installed"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			attention, notes := Check([]Disk{c.disk})
			if c.attention == "" && len(attention) > 0 || c.attention != "" && (len(attention) != 1 || !strings.Contains(attention[0], c.attention)) {
				t.Errorf("attention %q, want %q", attention, c.attention)
			}
			if c.note == "" && len(notes) > 0 || c.note != "" && (len(notes) != 1 || !strings.Contains(notes[0], c.note)) {
				t.Errorf("notes %q, want %q", notes, c.note)
			}
		})
	}
}

package disks

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func readSMART(t *testing.T, file string, change func(map[string]any)) *SMART {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		change(doc)
		b, _ = json.Marshal(doc)
	}
	s, err := parseSMART(b)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func get(doc map[string]any, path ...string) map[string]any {
	for _, p := range path {
		doc = doc[p].(map[string]any)
	}
	return doc
}

func TestSMARTFromVM(t *testing.T) {
	s := readSMART(t, "smart-sda.json", nil)
	if !s.Available || !s.Passed || s.Temperature != 31 || s.PowerOnHours != 1 || len(s.Problems) != 0 || !s.CanTest || s.LastTest != nil || s.Testing != 0 || s.ShortMinutes != 2 || s.LongMinutes != 54 {
		t.Errorf("sda: %+v", s)
	}
	s = readSMART(t, "smart-sda-tested.json", nil)
	if s.LastTest == nil || s.LastTest.Type != "Short offline" || !s.LastTest.Passed {
		t.Errorf("sda after a test: %+v", s.LastTest)
	}
	s = readSMART(t, "smart-nvme0n1.json", nil)
	if !s.Available || !s.Passed || s.Temperature != 50 || len(s.Problems) != 0 {
		t.Errorf("nvme0n1: %+v", s)
	}
	s = readSMART(t, "smart-vda.json", nil)
	if s.Available || s.Error != "/dev/vda: Unable to detect device type" {
		t.Errorf("vda: %+v", s)
	}
}

func TestSMARTProblems(t *testing.T) {
	s := readSMART(t, "smart-sda-tested.json", func(doc map[string]any) {
		doc["smart_status"] = map[string]any{"passed": false}
		for _, a := range get(doc, "ata_smart_attributes")["table"].([]any) {
			if a := a.(map[string]any); a["id"].(float64) == 5 {
				a["raw"] = map[string]any{"value": 12, "string": "12"}
				a["when_failed"] = "now"
			}
		}
		entry := get(doc, "ata_smart_self_test_log", "standard")["table"].([]any)[0].(map[string]any)
		entry["status"] = map[string]any{"value": 121, "string": "Completed: read failure", "passed": false}
		get(doc, "ata_smart_data", "self_test")["status"] = map[string]any{"value": 249, "remaining_percent": 90}
	})
	if s.Passed || s.Testing != 90 || s.LastTest.Passed || s.LastTest.Status != "Completed: read failure" ||
		len(s.Problems) != 2 || !strings.HasPrefix(s.Problems[0], "12 reallocated sectors") || !strings.Contains(s.Problems[1], "Reallocated_Sector_Ct") {
		t.Errorf("failing sda: %+v %+v", s, s.LastTest)
	}

	// The NVMe self-test log is written by hand after smartctl 7.4's
	// format: QEMU's NVMe disks do not run self-tests.
	s = readSMART(t, "smart-nvme0n1.json", func(doc map[string]any) {
		h := get(doc, "nvme_smart_health_information_log")
		h["critical_warning"] = 4 + 8
		h["media_errors"] = 3
		h["percentage_used"] = 104
		doc["nvme_self_test_log"] = map[string]any{
			"current_self_test_operation":          map[string]any{"value": 1, "string": "Short self-test in progress"},
			"current_self_test_completion_percent": 30,
			"table": []any{map[string]any{
				"self_test_code":   map[string]any{"value": 1, "string": "Short"},
				"self_test_result": map[string]any{"value": 0, "string": "Completed without error"},
				"power_on_hours":   120,
			}},
		}
	})
	want := []string{
		"critical warning: reliability degraded by media or internal errors, switched to read-only",
		"3 media errors (data the SSD could not read back)",
		"worn out: 104% of its rated writes used",
	}
	if strings.Join(s.Problems, "|") != strings.Join(want, "|") || !s.CanTest || s.Testing != 70 || s.LastTest.Type != "Short" || !s.LastTest.Passed || s.LastTest.Hours != 120 {
		t.Errorf("failing nvme: %+v %+v", s, s.LastTest)
	}
}

func TestSMARTStandby(t *testing.T) {
	out := `{"smartctl":{"messages":[{"string":"Device is in STANDBY mode, exit(2)","severity":"information"}],"exit_status":2}}`
	s, err := parseSMART([]byte(out))
	if err != nil || !s.Standby || s.Available {
		t.Fatalf("%+v, %v", s, err)
	}
}

func TestDetails(t *testing.T) {
	read := func(f string) *Details {
		t.Helper()
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		s, err := parseSMART(b)
		if err != nil || s.Details == nil {
			t.Fatalf("%s: %v, details %v", f, err, s.Details)
		}
		return s.Details
	}
	hdd := read("smart-hdd-made.json")
	n := func(p *int64) any {
		if p == nil {
			return nil
		}
		return *p
	}
	got := []any{hdd.Firmware, hdd.SSD, hdd.RPM, hdd.Interface, hdd.PhysicalSector, n(hdd.PowerCycles), n(hdd.StartStops), n(hdd.LoadCycles),
		n(hdd.Reallocated), n(hdd.Pending), n(hdd.Uncorrectable), n(hdd.CRCErrors), n(hdd.ErrorLog), n(hdd.Written), n(hdd.ReadBytes), len(hdd.Attributes)}
	want := []any{"82.00A82", false, 5400, "SATA 3.1 at 6.0 Gb/s", 4096, int64(112), int64(140), int64(27405),
		int64(8), int64(0), int64(0), int64(2), int64(3), int64(512000), nil, 10}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("hdd details\n got %v\nwant %v", got, want)
	}
	if hdd.Brand != "Western Digital" || hdd.Family != "Western Digital Red Plus" || hdd.Model != "WDC WD40EFZX-68AWUN0" || hdd.FormFactor != "3.5 inches" {
		t.Errorf("hdd identity = %q %q %q %q", hdd.Brand, hdd.Family, hdd.Model, hdd.FormFactor)
	}
	for _, c := range [][3]string{
		{"", "ST4000VN006-3CW104", "Seagate"},
		{"", "STORAGE X", ""},
		{"", "CT1000MX500SSD1", "Crucial"},
		{"", "KINGSTON SKC3000D2048G", "Kingston"},
		{"Toshiba N300/MN NAS HDD", "TOSHIBA HDWG480", "Toshiba"},
		{"", "Some Disk", ""},
	} {
		if got := brand(c[0], c[1]); got != c[2] {
			t.Errorf("brand(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	if a := hdd.Attributes[2]; a.ID != 5 || a.Thresh != 140 || !a.Prefailure || a.Raw != "8" {
		t.Errorf("attribute 5 = %+v", a)
	}
	nvme := read("smart-nvme0n1.json")
	if !nvme.SSD || nvme.Written == nil || *nvme.Written != 3*512000 || nvme.PercentUsed == nil || nvme.Unsafe == nil || len(nvme.Attributes) != 0 {
		t.Errorf("nvme details = %+v", nvme)
	}
}

package disks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// SMART is what a disk says about its own health.
type SMART struct {
	// Available is false for a disk without SMART (most virtual disks, some
	// USB enclosures); Error then says why, as smartctl put it.
	Available bool   `json:"available"`
	Error     string `json:"error,omitempty"`
	// Standby: the disk was asleep and not woken up; the other fields are
	// from the last reading while it was awake, if any.
	Standby bool `json:"standby,omitempty"`
	// Passed is the disk's own verdict; false means it expects to fail.
	Passed       bool `json:"passed"`
	Temperature  int  `json:"temperature,omitempty"` // degrees Celsius
	PowerOnHours int  `json:"power_on_hours,omitempty"`
	// Problems are early signs of failure, in words: reallocated sectors,
	// media errors, a worn-out SSD.
	Problems []string `json:"problems"`
	// LastTest is the newest self-test in the disk's log.
	LastTest *SelfTest `json:"last_test,omitempty"`
	// Testing is the percentage of a running self-test still to do; 0 when
	// no test runs.
	Testing int `json:"testing,omitempty"`
	// CanTest: the disk runs self-tests. ShortMinutes and LongMinutes are
	// how long the disk itself says they take; 0 when it does not say.
	CanTest      bool  `json:"can_test"`
	ShortMinutes int   `json:"short_minutes,omitempty"`
	LongMinutes  int   `json:"long_minutes,omitempty"`
	Read         int64 `json:"read"` // unix time of the reading
	// Details are the rest of what the disk reports, for the expanded view.
	Details *Details `json:"details,omitempty"`
}

// Details are what a disk says about itself beyond its health verdict:
// what it is, how it was used, and the counters that rise before it fails.
// A counter is nil when the disk does not keep it.
type Details struct {
	// Brand is the maker; Family the product line as smartctl's drive
	// database knows it ("Western Digital Red Plus", "Seagate IronWolf").
	Brand          string `json:"brand,omitempty"`
	Family         string `json:"family,omitempty"`
	Model          string `json:"model,omitempty"`
	FormFactor     string `json:"form_factor,omitempty"` // 3.5 inches, M.2
	Firmware       string `json:"firmware,omitempty"`
	SSD            bool   `json:"ssd,omitempty"`
	RPM            int    `json:"rpm,omitempty"`
	Interface      string `json:"interface,omitempty"` // SATA 3.3 at 6.0 Gb/s, NVMe 1.4
	LogicalSector  int    `json:"logical_sector,omitempty"`
	PhysicalSector int    `json:"physical_sector,omitempty"`
	PowerCycles    *int64 `json:"power_cycles,omitempty"`
	StartStops     *int64 `json:"start_stops,omitempty"`   // spin-ups (ATA 4)
	LoadCycles     *int64 `json:"load_cycles,omitempty"`   // head parkings (ATA 193)
	Reallocated    *int64 `json:"reallocated,omitempty"`   // ATA 5
	Pending        *int64 `json:"pending,omitempty"`       // ATA 197
	Uncorrectable  *int64 `json:"uncorrectable,omitempty"` // ATA 198
	CRCErrors      *int64 `json:"crc_errors,omitempty"`    // ATA 199: cable or connector
	ErrorLog       *int64 `json:"error_log,omitempty"`     // entries in the disk's error log
	Written        *int64 `json:"written,omitempty"`       // bytes
	ReadBytes      *int64 `json:"read_bytes,omitempty"`
	PercentUsed    *int   `json:"percent_used,omitempty"` // of the rated writes (NVMe)
	AvailableSpare *int   `json:"available_spare,omitempty"`
	SpareThreshold *int   `json:"spare_threshold,omitempty"`
	Unsafe         *int64 `json:"unsafe_shutdowns,omitempty"`
	MediaErrors    *int64 `json:"media_errors,omitempty"`
	// Attributes is the ATA attribute table as the disk reports it.
	Attributes []Attribute `json:"attributes,omitempty"`
}

// Attribute is one row of the ATA SMART attribute table.
type Attribute struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Value  int    `json:"value"` // normalised: higher is better
	Worst  int    `json:"worst"`
	Thresh int    `json:"thresh"` // the disk counts as failing below this
	Raw    string `json:"raw"`
	// Failed: "now" or "past" when Value is or was at or below Thresh.
	Failed string `json:"failed,omitempty"`
	// Prefailure: dropping below the threshold predicts failure (rather
	// than old age).
	Prefailure bool `json:"prefailure,omitempty"`
}

// SelfTest is one entry of a disk's self-test log.
type SelfTest struct {
	Type   string `json:"type"` // Short offline, Extended offline, Short, Extended, ...
	Passed bool   `json:"passed"`
	Status string `json:"status"`
	Hours  int    `json:"hours"` // the disk's power-on hours when it ran
}

type smartDoc struct {
	Smartctl struct {
		Messages []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
		ExitStatus int `json:"exit_status"`
	} `json:"smartctl"`
	Device *struct {
		Protocol string `json:"protocol"`
	} `json:"device"`
	Firmware    string `json:"firmware_version"`
	ModelName   string `json:"model_name"`
	ModelFamily string `json:"model_family"`
	FormFactor  *struct {
		Name string `json:"name"`
	} `json:"form_factor"`
	RotationRate   *int   `json:"rotation_rate"`
	LogicalSector  int    `json:"logical_block_size"`
	PhysicalSector int    `json:"physical_block_size"`
	PowerCycles    *int64 `json:"power_cycle_count"`
	SATAVersion    *struct {
		String string `json:"string"`
	} `json:"sata_version"`
	InterfaceSpeed *struct {
		Current struct {
			String string `json:"string"`
		} `json:"current"`
	} `json:"interface_speed"`
	NVMeVersion *struct {
		String string `json:"string"`
	} `json:"nvme_version"`
	ATAErrorLog *struct {
		Summary *struct {
			Count int64 `json:"count"`
		} `json:"summary"`
	} `json:"ata_smart_error_log"`
	SmartSupport *struct {
		Available bool `json:"available"`
		Enabled   bool `json:"enabled"`
	} `json:"smart_support"`
	SmartStatus *struct {
		Passed bool `json:"passed"`
	} `json:"smart_status"`
	Temperature *struct {
		Current int `json:"current"`
	} `json:"temperature"`
	PowerOnTime *struct {
		Hours int `json:"hours"`
	} `json:"power_on_time"`
	ATAData *struct {
		SelfTest *struct {
			Status struct {
				Value            int `json:"value"`
				RemainingPercent int `json:"remaining_percent"`
			} `json:"status"`
			PollingMinutes struct {
				Short    int `json:"short"`
				Extended int `json:"extended"`
			} `json:"polling_minutes"`
		} `json:"self_test"`
		Capabilities *struct {
			SelfTestsSupported bool `json:"self_tests_supported"`
		} `json:"capabilities"`
	} `json:"ata_smart_data"`
	ATAAttributes *struct {
		Table []struct {
			ID         int    `json:"id"`
			Name       string `json:"name"`
			Value      int    `json:"value"`
			Worst      int    `json:"worst"`
			Thresh     int    `json:"thresh"`
			WhenFailed string `json:"when_failed"`
			Flags      struct {
				Prefailure bool `json:"prefailure"`
			} `json:"flags"`
			Raw struct {
				Value  int64  `json:"value"`
				String string `json:"string"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	ATASelfTestLog *struct {
		Standard *struct {
			Table []struct {
				Type struct {
					String string `json:"string"`
				} `json:"type"`
				Status struct {
					String string `json:"string"`
					Passed *bool  `json:"passed"`
				} `json:"status"`
				LifetimeHours int `json:"lifetime_hours"`
			} `json:"table"`
		} `json:"standard"`
	} `json:"ata_smart_self_test_log"`
	NVMeHealth *struct {
		CriticalWarning int   `json:"critical_warning"`
		AvailableSpare  int   `json:"available_spare"`
		SpareThreshold  int   `json:"available_spare_threshold"`
		PercentageUsed  int   `json:"percentage_used"`
		MediaErrors     int64 `json:"media_errors"`
		DataRead        int64 `json:"data_units_read"`
		DataWritten     int64 `json:"data_units_written"`
		UnsafeShutdowns int64 `json:"unsafe_shutdowns"`
		ErrorLog        int64 `json:"num_err_log_entries"`
	} `json:"nvme_smart_health_information_log"`
	NVMeSelfTestLog *struct {
		Current struct {
			Value int `json:"value"`
		} `json:"current_self_test_operation"`
		CompletionPercent int `json:"current_self_test_completion_percent"`
		Table             []struct {
			Code struct {
				String string `json:"string"`
			} `json:"self_test_code"`
			Result struct {
				Value  int    `json:"value"`
				String string `json:"string"`
			} `json:"self_test_result"`
			PowerOnHours int `json:"power_on_hours"`
		} `json:"table"`
	} `json:"nvme_self_test_log"`
}

// ataWatch are the ATA attributes that count up before a disk fails, with
// what a non-zero raw value means.
var ataWatch = map[int]string{
	5:   "%d reallocated sectors (bad sectors the disk replaced)",
	187: "%d uncorrectable read errors reported",
	197: "%d sectors waiting to be reallocated (unreadable now)",
	198: "%d sectors that could not be read or repaired",
}

// parseSMART reads smartctl --json -a output. smartctl's exit status is a
// bit mask in which most bits report on the disk, not on smartctl, so the
// document is read whatever the status was.
func parseSMART(out []byte) (*SMART, error) {
	var d smartDoc
	if err := json.Unmarshal(out, &d); err != nil {
		return nil, fmt.Errorf("smartctl --json: %w", err)
	}
	s := &SMART{Problems: []string{}}
	for _, m := range d.Smartctl.Messages {
		if strings.Contains(m.String, "STANDBY") {
			s.Standby = true
			return s, nil
		}
	}
	if d.SmartSupport == nil || !d.SmartSupport.Available {
		s.Error = "no SMART"
		for _, m := range d.Smartctl.Messages {
			if m.Severity == "error" {
				s.Error = m.String
				break
			}
		}
		return s, nil
	}
	if !d.SmartSupport.Enabled {
		s.Error = "SMART is switched off on this disk (smartctl -s on turns it on)"
		return s, nil
	}
	s.Available = true
	s.Passed = d.SmartStatus == nil || d.SmartStatus.Passed
	if d.Temperature != nil {
		s.Temperature = d.Temperature.Current
	}
	if d.PowerOnTime != nil {
		s.PowerOnHours = d.PowerOnTime.Hours
	}

	if a := d.ATAAttributes; a != nil {
		for _, attr := range a.Table {
			if f, ok := ataWatch[attr.ID]; ok && attr.Raw.Value > 0 {
				s.Problems = append(s.Problems, fmt.Sprintf(f, attr.Raw.Value))
			}
			if attr.WhenFailed == "now" {
				s.Problems = append(s.Problems, fmt.Sprintf("attribute %s is below the maker's threshold", attr.Name))
			}
		}
	}
	if a := d.ATAData; a != nil {
		s.CanTest = a.Capabilities != nil && a.Capabilities.SelfTestsSupported
		// Status values 0xf1-0xf9: a test is running.
		if st := a.SelfTest; st != nil {
			if st.Status.Value>>4 == 0xf {
				s.Testing = max(st.Status.RemainingPercent, 1)
			}
			s.ShortMinutes, s.LongMinutes = st.PollingMinutes.Short, st.PollingMinutes.Extended
		}
	}
	if l := d.ATASelfTestLog; l != nil && l.Standard != nil && len(l.Standard.Table) > 0 {
		t := l.Standard.Table[0] // newest first
		s.LastTest = &SelfTest{Type: t.Type.String, Status: t.Status.String, Hours: t.LifetimeHours,
			Passed: t.Status.Passed == nil || *t.Status.Passed}
	}

	if h := d.NVMeHealth; h != nil {
		if w := h.CriticalWarning; w != 0 {
			s.Problems = append(s.Problems, nvmeWarning(w))
		}
		if h.MediaErrors > 0 {
			s.Problems = append(s.Problems, fmt.Sprintf("%d media errors (data the SSD could not read back)", h.MediaErrors))
		}
		if h.PercentageUsed >= 100 {
			s.Problems = append(s.Problems, fmt.Sprintf("worn out: %d%% of its rated writes used", h.PercentageUsed))
		}
	}
	s.Details = details(&d)
	if l := d.NVMeSelfTestLog; l != nil {
		s.CanTest = true
		if l.Current.Value != 0 {
			s.Testing = max(100-l.CompletionPercent, 1)
		}
		if len(l.Table) > 0 {
			t := l.Table[0]
			s.LastTest = &SelfTest{Type: t.Code.String, Status: t.Result.String, Hours: t.PowerOnHours,
				Passed: t.Result.Value == 0}
		}
	}
	return s, nil
}

func ptr[T any](v T) *T { return &v }

// brands are the makers of disks, by how their product lines (smartctl's
// model family) or model names start.
var brands = []struct{ prefix, name string }{
	{"Western Digital", "Western Digital"}, {"WDC ", "Western Digital"}, {"WD_", "Western Digital"}, {"WD ", "Western Digital"},
	{"Seagate", "Seagate"}, {"ST", "Seagate"}, {"Toshiba", "Toshiba"}, {"TOSHIBA", "Toshiba"},
	{"HGST", "HGST"}, {"Hitachi", "Hitachi"}, {"Samsung", "Samsung"}, {"SAMSUNG", "Samsung"},
	{"Kingston", "Kingston"}, {"KINGSTON", "Kingston"}, {"Crucial", "Crucial"}, {"CT", "Crucial"},
	{"Micron", "Micron"}, {"Intel", "Intel"}, {"INTEL", "Intel"}, {"SanDisk", "SanDisk"},
	{"SK hynix", "SK hynix"}, {"SKHynix", "SK hynix"}, {"Lexar", "Lexar"}, {"Corsair", "Corsair"},
	{"ADATA", "ADATA"}, {"Transcend", "Transcend"}, {"Patriot", "Patriot"}, {"TEAM", "Team Group"}, {"QEMU", "QEMU"},
}

// brand names the maker of a disk, or "" when its family and model do not
// say. Seagate (ST) and Crucial (CT) models start with letters and digits.
func brand(family, model string) string {
	for _, s := range []string{family, model} {
		for _, b := range brands {
			if !strings.HasPrefix(s, b.prefix) {
				continue
			}
			if (b.prefix == "ST" || b.prefix == "CT") && (len(s) < 3 || s[2] < '0' || s[2] > '9') {
				continue
			}
			return b.name
		}
	}
	return ""
}

// details reads the facts and counters of a disk out of smartctl's
// document.
func details(d *smartDoc) *Details {
	x := &Details{Firmware: d.Firmware, Model: d.ModelName, Family: d.ModelFamily, Brand: brand(d.ModelFamily, d.ModelName),
		LogicalSector: d.LogicalSector, PhysicalSector: d.PhysicalSector, PowerCycles: d.PowerCycles}
	if f := d.FormFactor; f != nil {
		x.FormFactor = f.Name
	}
	if r := d.RotationRate; r != nil {
		x.RPM, x.SSD = *r, *r == 0
	}
	if v := d.SATAVersion; v != nil {
		x.Interface = v.String
		if sp := d.InterfaceSpeed; sp != nil && sp.Current.String != "" {
			x.Interface += " at " + sp.Current.String
		}
	}
	if l := d.ATAErrorLog; l != nil && l.Summary != nil {
		x.ErrorLog = ptr(l.Summary.Count)
	}
	if a := d.ATAAttributes; a != nil {
		for _, t := range a.Table {
			x.Attributes = append(x.Attributes, Attribute{ID: t.ID, Name: t.Name, Value: t.Value, Worst: t.Worst, Thresh: t.Thresh,
				Raw: t.Raw.String, Failed: strings.TrimSpace(t.WhenFailed), Prefailure: t.Flags.Prefailure})
			raw := t.Raw.Value
			switch t.ID {
			case 4:
				x.StartStops = ptr(raw)
			case 5:
				x.Reallocated = ptr(raw)
			case 193:
				x.LoadCycles = ptr(raw)
			case 197:
				x.Pending = ptr(raw)
			case 198:
				x.Uncorrectable = ptr(raw)
			case 199:
				x.CRCErrors = ptr(raw)
			case 241, 242:
				// The unit is in the name, where makers say it at all.
				unit := int64(0)
				switch {
				case strings.HasPrefix(t.Name, "Total_LBAs_"):
					unit = int64(max(d.LogicalSector, 512))
				case strings.Contains(t.Name, "32MiB"):
					unit = 32 << 20
				case strings.HasSuffix(t.Name, "_GiB"):
					unit = 1 << 30
				}
				if unit > 0 && t.ID == 241 {
					x.Written = ptr(raw * unit)
				} else if unit > 0 {
					x.ReadBytes = ptr(raw * unit)
				}
			}
		}
	}
	if h := d.NVMeHealth; h != nil {
		x.SSD = true
		if v := d.NVMeVersion; v != nil {
			x.Interface = "NVMe " + v.String
		}
		// Data units are thousands of 512-byte blocks.
		x.Written, x.ReadBytes = ptr(h.DataWritten*512000), ptr(h.DataRead*512000)
		x.PercentUsed, x.AvailableSpare, x.SpareThreshold = ptr(h.PercentageUsed), ptr(h.AvailableSpare), ptr(h.SpareThreshold)
		x.Unsafe, x.MediaErrors, x.ErrorLog = ptr(h.UnsafeShutdowns), ptr(h.MediaErrors), ptr(h.ErrorLog)
	}
	return x
}

// nvmeWarning reads the critical warning bits of an NVMe health log.
func nvmeWarning(w int) string {
	var what []string
	for bit, text := range []string{
		"spare space below the threshold",
		"temperature out of range",
		"reliability degraded by media or internal errors",
		"switched to read-only",
		"volatile memory backup failed",
		"persistent memory region read-only",
	} {
		if w&(1<<bit) != 0 {
			what = append(what, text)
		}
	}
	return "critical warning: " + strings.Join(what, ", ")
}

// ReadSMART reads a disk's SMART data without waking it up.
func ReadSMART(ctx context.Context, path string) (*SMART, error) {
	out, err := run(ctx, "smartctl", "--json=c", "-a", "-n", "standby", path)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return nil, err // not installed, or could not run at all
	}
	return parseSMART(out)
}

// StartTest starts a short or long self-test; the disk runs it by itself.
func StartTest(ctx context.Context, path, kind string) error {
	if kind != "short" && kind != "long" {
		return rpc.BadRequest("the test is short or long")
	}
	out, err := run(ctx, "smartctl", "--json=c", "-t", kind, path)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return err
	}
	var d smartDoc
	if json.Unmarshal(out, &d) != nil {
		return fmt.Errorf("smartctl -t %s: no answer", kind)
	}
	// Bits 0-2: the command line, the device or a SMART command failed.
	if d.Smartctl.ExitStatus&0b111 != 0 {
		msg := "the disk refused the self-test"
		for _, m := range d.Smartctl.Messages {
			msg = m.String
		}
		return &rpc.Error{Code: rpc.CodeFailed, Message: msg}
	}
	return nil
}

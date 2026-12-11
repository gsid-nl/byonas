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
			WhenFailed string `json:"when_failed"`
			Raw        struct {
				Value int64 `json:"value"`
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

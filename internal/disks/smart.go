package disks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"packrat/internal/sys"
	"packrat/internal/tz"
)

// SMART is the health summary of one disk.
type SMART struct {
	Available      bool       `json:"available"`
	Standby        bool       `json:"standby"` // spun down; not woken to read SMART
	Protocol       string     `json:"protocol,omitempty"`
	Passed         *bool      `json:"passed,omitempty"`
	TemperatureC   *int       `json:"temperature_c,omitempty"`
	PowerOnHours   *int64     `json:"power_on_hours,omitempty"`
	PowerCycles    *int64     `json:"power_cycles,omitempty"`
	PercentageUsed *int       `json:"percentage_used,omitempty"` // NVMe wear
	Attributes     []Attr     `json:"attributes,omitempty"`
	SelfTests      []SelfTest `json:"self_tests,omitempty"`
	Health         string     `json:"health"` // ok, watch, failing, unknown
	Notes          []string   `json:"notes,omitempty"`
	Error          string     `json:"error,omitempty"`
	// Testing: a self-test runs inside the drive. It makes no reads the
	// kernel can count, and spinning the disk down would end it.
	Testing bool `json:"testing,omitempty"`
	// ReadAt is when these were read. For a sleeping disk it's when that
	// was seen, and Last has what it said when it was last awake (Phase 22).
	ReadAt *time.Time `json:"read_at,omitempty"`
	Last   *SMART     `json:"last,omitempty"`
}

// Attr is one ATA SMART attribute.
type Attr struct {
	ID         int    `json:"id"`
	Name       string `json:"name"`
	Value      int    `json:"value"`
	Worst      int    `json:"worst"`
	Thresh     int    `json:"thresh"`
	Raw        string `json:"raw"`
	RawValue   int64  `json:"raw_value"`
	WhenFailed string `json:"when_failed,omitempty"`
	Key        bool   `json:"key"`    // shown in the "key attributes" view
	Status     string `json:"status"` // ok, watch, failing, note
}

// SelfTest is one entry of the self-test log.
type SelfTest struct {
	Type          string `json:"type"`
	Status        string `json:"status"`
	Passed        bool   `json:"passed"`
	LifetimeHours int64  `json:"lifetime_hours"`
}

// keyAttrs are the attributes the Disk detail screen shows by default.
var keyAttrs = map[int]bool{4: true, 5: true, 9: true, 10: true, 12: true, 22: true, 187: true, 188: true, 193: true, 194: true, 196: true, 197: true, 198: true, 199: true}

type smartJSON struct {
	Smartctl struct {
		Messages []struct {
			String   string `json:"string"`
			Severity string `json:"severity"`
		} `json:"messages"`
	} `json:"smartctl"`
	Device struct {
		Protocol string `json:"protocol"`
	} `json:"device"`
	SmartSupport *struct {
		Available bool `json:"available"`
		Enabled   bool `json:"enabled"`
	} `json:"smart_support"`
	SmartStatus *struct {
		Passed bool `json:"passed"`
	} `json:"smart_status"`
	ATAData *struct {
		SelfTest struct {
			Status struct {
				Value int `json:"value"`
			} `json:"status"`
		} `json:"self_test"`
	} `json:"ata_smart_data"`
	Temperature *struct {
		Current int `json:"current"`
	} `json:"temperature"`
	PowerOnTime *struct {
		Hours int64 `json:"hours"`
	} `json:"power_on_time"`
	PowerCycleCount *int64 `json:"power_cycle_count"`
	ATAAttributes   *struct {
		Table []struct {
			ID         int    `json:"id"`
			Name       string `json:"name"`
			Value      int    `json:"value"`
			Worst      int    `json:"worst"`
			Thresh     int    `json:"thresh"`
			WhenFailed string `json:"when_failed"`
			Raw        struct {
				Value  int64  `json:"value"`
				String string `json:"string"`
			} `json:"raw"`
		} `json:"table"`
	} `json:"ata_smart_attributes"`
	ATASelfTests *struct {
		Standard struct {
			Table []struct {
				Type struct {
					String string `json:"string"`
				} `json:"type"`
				Status struct {
					String string `json:"string"`
					Passed bool   `json:"passed"`
				} `json:"status"`
				LifetimeHours int64 `json:"lifetime_hours"`
			} `json:"table"`
		} `json:"standard"`
	} `json:"ata_smart_self_test_log"`
	NVMeHealth *struct {
		Temperature    int   `json:"temperature"`
		PercentageUsed int   `json:"percentage_used"`
		PowerCycles    int64 `json:"power_cycles"`
		PowerOnHours   int64 `json:"power_on_hours"`
		MediaErrors    int64 `json:"media_errors"`
	} `json:"nvme_smart_health_information_log"`
}

// ReadSMART runs smartctl in display-only mode and never wakes a disk in
// standby.
func ReadSMART(ctx context.Context, r sys.Runner, dev string) *SMART {
	return readSMART(ctx, r, "-x", "--json", "-n", "standby,0", dev)
}

// WakeSMART reads a disk's SMART even when that wakes it: only for a
// sleeping disk whose readings got old (Phase 22, Q67).
func WakeSMART(ctx context.Context, r sys.Runner, dev string) *SMART {
	return readSMART(ctx, r, "-x", "--json", dev)
}

func readSMART(ctx context.Context, r sys.Runner, args ...string) *SMART {
	s := runSMART(ctx, r, args...)
	at := tz.Now().UTC()
	s.ReadAt = &at
	return s
}

func runSMART(ctx context.Context, r sys.Runner, args ...string) *SMART {
	out, err := r.Run(ctx, "smartctl", args...)
	var ee *sys.ExitError
	if err != nil && !errors.As(err, &ee) {
		return &SMART{Health: "unknown", Error: err.Error()}
	}
	// smartctl's exit status is a bit mask that is non-zero for many
	// harmless reasons; the JSON is what counts.
	s, perr := ParseSMART(out)
	if perr != nil {
		msg := perr.Error()
		if err != nil {
			msg = err.Error()
		}
		return &SMART{Health: "unknown", Error: msg}
	}
	if ee != nil {
		ApplyExitStatus(s, ee.Code)
	}
	return s
}

// ApplyExitStatus adds what smartctl's exit status bits say about the
// disk (see smartctl(8), "EXIT STATUS"). Bits 0–2 are about the command,
// not the disk, and are ignored when the JSON parsed.
func ApplyExitStatus(s *SMART, code int) {
	if s.Standby || !s.Available {
		return
	}
	add := func(level, note string) {
		s.Health = worse(s.Health, level)
		s.Notes = append(s.Notes, note)
	}
	if code&8 != 0 {
		add("failing", "SMART reports the disk is failing")
	}
	if code&16 != 0 {
		add("failing", "A pre-failure attribute is at or below its threshold")
	}
	if code&32 != 0 {
		add("watch", "An attribute was at or below its threshold in the past")
	}
	if code&64 != 0 {
		add("ok", "The drive's error log has entries")
	}
	if code&128 != 0 {
		add("watch", "The self-test log has errors")
	}
}

// ParseSMART turns smartctl -x --json output into a SMART summary.
func ParseSMART(data []byte) (*SMART, error) {
	var j smartJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, err
	}
	s := &SMART{Protocol: j.Device.Protocol, Health: "unknown"}
	for _, m := range j.Smartctl.Messages {
		up := strings.ToUpper(m.String)
		if strings.Contains(up, "STANDBY") || strings.Contains(up, "SLEEP") {
			s.Standby = true
			s.Notes = append(s.Notes, "Disk is spun down; SMART not read to avoid waking it")
			return s, nil
		}
	}
	if j.SmartSupport != nil {
		s.Available = j.SmartSupport.Available
	}
	if j.NVMeHealth != nil {
		s.Available = true
	}
	if !s.Available {
		s.Notes = append(s.Notes, "SMART is not available on this device")
		return s, nil
	}
	if j.SmartStatus != nil {
		p := j.SmartStatus.Passed
		s.Passed = &p
	}
	if j.Temperature != nil && j.Temperature.Current > 0 {
		t := j.Temperature.Current
		s.TemperatureC = &t
	}
	if j.PowerOnTime != nil {
		h := j.PowerOnTime.Hours
		s.PowerOnHours = &h
	}
	s.PowerCycles = j.PowerCycleCount
	// 0xF0–0xFF: a test runs, the low digit being tenths left to do
	s.Testing = j.ATAData != nil && j.ATAData.SelfTest.Status.Value>>4 == 15
	health := "ok"
	if j.ATAAttributes != nil {
		for _, a := range j.ATAAttributes.Table {
			attr := Attr{ID: a.ID, Name: strings.ReplaceAll(a.Name, "_", " "), Value: a.Value, Worst: a.Worst,
				Thresh: a.Thresh, Raw: a.Raw.String, RawValue: a.Raw.Value, WhenFailed: a.WhenFailed, Key: keyAttrs[a.ID], Status: "ok"}
			if attr.Raw == "" {
				attr.Raw = strconv.FormatInt(a.Raw.Value, 10)
			}
			switch {
			case a.WhenFailed == "now":
				attr.Status = "failing"
			case a.WhenFailed != "":
				// "past": below its threshold once (a hot day), not now (#49)
				attr.Status = "watch"
			case (a.ID == 5 || a.ID == 196 || a.ID == 197 || a.ID == 198) && a.Raw.Value > 0:
				attr.Status = "watch"
			case a.ID == 199 && a.Raw.Value > 0:
				attr.Status = "note"
			}
			s.Attributes = append(s.Attributes, attr)
			health = worse(health, attr.Status)
			switch attr.Status {
			case "failing":
				s.Notes = append(s.Notes, fmt.Sprintf("%s failed (%s)", attr.Name, a.WhenFailed))
			case "watch":
				if a.WhenFailed != "" {
					s.Notes = append(s.Notes, fmt.Sprintf("%s was at or below its threshold in the past", attr.Name))
				} else {
					s.Notes = append(s.Notes, fmt.Sprintf("%s: %s", attr.Name, attr.Raw))
				}
			case "note":
				s.Notes = append(s.Notes, fmt.Sprintf("%s: %s (usually a cable or connection problem)", attr.Name, attr.Raw))
			}
		}
	}
	if j.ATASelfTests != nil {
		for _, t := range j.ATASelfTests.Standard.Table {
			s.SelfTests = append(s.SelfTests, SelfTest{Type: t.Type.String, Status: t.Status.String, Passed: t.Status.Passed, LifetimeHours: t.LifetimeHours})
		}
	}
	if n := j.NVMeHealth; n != nil {
		if s.TemperatureC == nil && n.Temperature > 0 {
			t := n.Temperature
			s.TemperatureC = &t
		}
		if s.PowerOnHours == nil {
			h := n.PowerOnHours
			s.PowerOnHours = &h
		}
		pu := n.PercentageUsed
		s.PercentageUsed = &pu
		if n.MediaErrors > 0 {
			health = worse(health, "watch")
			s.Notes = append(s.Notes, strconv.FormatInt(n.MediaErrors, 10)+" NVMe media errors")
		}
	}
	if s.Passed != nil && !*s.Passed {
		health = "failing"
	}
	s.Health = health
	return s, nil
}

func worse(a, b string) string {
	rank := map[string]int{"ok": 0, "note": 0, "watch": 1, "failing": 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

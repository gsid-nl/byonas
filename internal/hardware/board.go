package hardware

import (
	"strconv"
	"strings"
	"time"
)

// Board is the machine itself, from the firmware's DMI table: its maker
// and model, the firmware, and the memory slots with what is in them.
// Read without dmidecode: /sys/class/dmi/id, and the MEMORY_* properties
// udev takes from the table. The serial numbers are left out. An ARM board
// has no DMI table: only its name, from the device tree.
type Board struct {
	Vendor   string `json:"vendor,omitempty"`
	Name     string `json:"name,omitempty"`
	Product  string `json:"product,omitempty"` // the system's name, when it is not the board's (a brand PC)
	BIOS     string `json:"bios,omitempty"`    // version, and date as YYYY-MM-DD
	AssetTag string `json:"asset_tag,omitempty"`
	// Slots is how many memory slots the board has, MaxMemory how much
	// memory it takes, in bytes.
	Slots     int      `json:"slots,omitempty"`
	MaxMemory uint64   `json:"max_memory,omitempty"`
	Modules   []Module `json:"modules"`
}

// Module is a memory module in a slot.
type Module struct {
	Slot         string `json:"slot"`
	Size         uint64 `json:"size"`
	Type         string `json:"type,omitempty"`      // DDR4
	Form         string `json:"form,omitempty"`      // DIMM, SODIMM
	Speed        int    `json:"speed,omitempty"`     // MT/s it runs at
	MaxSpeed     int    `json:"max_speed,omitempty"` // MT/s it reports it can do
	Manufacturer string `json:"manufacturer,omitempty"`
	Part         string `json:"part,omitempty"`
	Rank         int    `json:"rank,omitempty"`
}

// placeholder says whether a DMI string is what a maker leaves when it
// does not fill the field in.
func placeholder(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "default string", "to be filled by o.e.m.", "not specified", "not applicable", "system product name", "system manufacturer",
		"x.x", "unknown", "none", "n/a", "0123456789", "9876543210", "00000000", "undefined", "base board serial number", "chassis serial number":
		return true
	}
	return false
}

func (r *Reader) dmi(name string) string {
	v := r.read("sys/class/dmi/id/" + name)
	if placeholder(v) {
		return ""
	}
	return v
}

// board reads the Board once: it does not change while the machine runs.
func (r *Reader) board() *Board {
	r.boardOnce.Do(func() { r.boardInfo = r.readBoard() })
	return r.boardInfo
}

func (r *Reader) readBoard() *Board {
	b := &Board{Vendor: r.dmi("board_vendor"), Name: r.dmi("board_name"), Modules: []Module{}}
	if b.Vendor == "" {
		b.Vendor = r.dmi("sys_vendor")
	}
	if p := r.dmi("product_name"); p != "" && p != b.Name {
		if b.Name == "" {
			b.Name = p
		} else {
			b.Product = p
		}
	}
	if v := r.dmi("bios_version"); v != "" {
		b.BIOS = v
		if d, err := time.Parse("01/02/2006", r.dmi("bios_date")); err == nil {
			b.BIOS += " (" + d.Format("2006-01-02") + ")"
		}
	}
	if b.Name == "" {
		// An ARM board has no DMI table: its device tree names it,
		// "Raspberry Pi 5 Model B Rev 1.0".
		b.Name = strings.TrimSpace(strings.TrimRight(r.read("sys/firmware/devicetree/base/model"), "\x00"))
	}
	b.AssetTag = r.dmi("chassis_asset_tag")
	if b.AssetTag == "" {
		b.AssetTag = r.dmi("board_asset_tag")
	}

	// udev's record of the DMI table: E:MEMORY_DEVICE_0_SIZE=17179869184.
	props := map[string]string{}
	for l := range strings.SplitSeq(r.read("run/udev/data/+dmi:id"), "\n") {
		if kv, ok := strings.CutPrefix(l, "E:"); ok {
			if k, v, ok := strings.Cut(kv, "="); ok {
				props[k] = strings.TrimSpace(v)
			}
		}
	}
	num := func(k string) int { n, _ := strconv.Atoi(props[k]); return n }
	b.Slots = num("MEMORY_ARRAY_NUM_DEVICES")
	b.MaxMemory, _ = strconv.ParseUint(props["MEMORY_ARRAY_MAX_CAPACITY"], 10, 64)
	for i := 0; i < max(b.Slots, 64); i++ {
		p := "MEMORY_DEVICE_" + strconv.Itoa(i) + "_"
		if _, ok := props[p+"LOCATOR"]; !ok {
			if i >= b.Slots {
				break
			}
			continue
		}
		size, _ := strconv.ParseUint(props[p+"SIZE"], 10, 64)
		if size == 0 || props[p+"PRESENT"] == "0" {
			continue // an empty slot
		}
		m := Module{Slot: props[p+"LOCATOR"], Size: size, Type: props[p+"TYPE"], Form: props[p+"FORM_FACTOR"],
			Speed: num(p + "CONFIGURED_SPEED_MTS"), MaxSpeed: num(p + "SPEED_MTS"), Rank: num(p + "RANK")}
		if !placeholder(props[p+"MANUFACTURER"]) {
			m.Manufacturer = props[p+"MANUFACTURER"]
		}
		if !placeholder(props[p+"PART_NUMBER"]) {
			m.Part = props[p+"PART_NUMBER"]
		}
		if placeholder(m.Type) {
			m.Type = ""
		}
		b.Modules = append(b.Modules, m)
	}
	if b.Slots < len(b.Modules) {
		b.Slots = len(b.Modules)
	}
	return b
}

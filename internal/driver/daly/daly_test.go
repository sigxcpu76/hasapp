package daly

import (
	"encoding/binary"
	"testing"
)

func TestFrameBuildAndVerify(t *testing.T) {
	// Standard Daly 0x90 request: A5 40 90 08 00 00 00 00 00 00 00 00 7D
	f := buildFrame(0x40, 0x90, [8]byte{})
	if f[12] != 0x7D {
		t.Fatalf("checksum = 0x%02X, want 0x7D", f[12])
	}
	if err := verifyFrame(f[:], 0x90); err != nil {
		t.Fatalf("verifyFrame: %v", err)
	}
}

func TestParseDalyResponses(t *testing.T) {
	vals := make(map[string]any)

	// 0x90: 53.2V (532), current -12.5A (30000-125=29875), SOC 84.5% (845)
	var d90 [8]byte
	binary.BigEndian.PutUint16(d90[0:2], 532)
	binary.BigEndian.PutUint16(d90[4:6], 29875)
	binary.BigEndian.PutUint16(d90[6:8], 845)
	parse0x90(d90, vals)

	// 0x91: max 3340mV, min 3325mV
	var d91 [8]byte
	binary.BigEndian.PutUint16(d91[0:2], 3340)
	binary.BigEndian.PutUint16(d91[3:5], 3325)
	parse0x91(d91, vals)

	// 0x92: max 28C (68), min 22C (62)
	parse0x92([8]byte{68, 1, 62, 2}, vals)

	// 0x93: discharging (2), chgMOS=1, dischgMOS=1, 150000 mAh
	var d93 [8]byte
	d93[0], d93[1], d93[2] = 2, 1, 1
	binary.BigEndian.PutUint32(d93[4:8], 150000)
	parse0x93(d93, vals)

	if vals["battery_voltage"] != 53.2 || vals["battery_current"] != -12.5 || vals["battery_soc"] != 84.5 {
		t.Fatalf("unexpected 0x90 values: %+v", vals)
	}
	if vals["cell_voltage_delta"] != 15 || vals["temperature_max"] != 28 || vals["temperature_min"] != 22 {
		t.Fatalf("unexpected 0x91/0x92 values: %+v", vals)
	}
	if vals["battery_state"] != "Discharging" || vals["remaining_capacity"] != 150.0 {
		t.Fatalf("unexpected 0x93 values: %+v", vals)
	}
}

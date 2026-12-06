package pylontech

import (
	"encoding/binary"
	"testing"
)

func TestParseAnalogInfo(t *testing.T) {
	// Construct a 15-cell US5000-style payload (userDef=0x04 with 24-bit Ah).
	var buf []byte
	buf = append(buf, 0x00, 0x02) // infoflag, pack addr
	buf = append(buf, 15)         // 15 cells
	for i := range 15 {
		buf = binary.BigEndian.AppendUint16(buf, uint16(3320+i)) // 3.320V..3.334V
	}
	buf = append(buf, 5) // 5 temps: BMS + 4 cell sensors
	temps := []uint16{3011, 2971, 2981, 2991, 2961}
	for _, rawT := range temps {
		buf = binary.BigEndian.AppendUint16(buf, rawT)
	}
	cur := int16(-1520)
	buf = binary.BigEndian.AppendUint16(buf, uint16(cur)) // -15.20 A
	buf = binary.BigEndian.AppendUint16(buf, 49905)                // 49.905 V
	buf = binary.BigEndian.AppendUint16(buf, 0xFFFF)               // capped 16-bit remain
	buf = append(buf, 0x04)                                        // extended 24-bit Ah
	buf = binary.BigEndian.AppendUint16(buf, 0xFFFF)               // capped 16-bit total
	buf = binary.BigEndian.AppendUint16(buf, 128)                  // 128 cycles
	// 24-bit remain = 80000 mAh (80.0 Ah), total = 100000 mAh (100.0 Ah)
	buf = append(buf, 0x01, 0x38, 0x80, 0x01, 0x86, 0xA0)

	vals, err := parseAnalogInfo(buf)
	if err != nil {
		t.Fatalf("parseAnalogInfo: %v", err)
	}
	if vals["battery_voltage"] != 49.905 {
		t.Fatalf("voltage = %v, want 49.905", vals["battery_voltage"])
	}
	if vals["battery_current"] != -15.2 {
		t.Fatalf("current = %v, want -15.2", vals["battery_current"])
	}
	if vals["battery_soc"] != 80.0 {
		t.Fatalf("soc = %v, want 80.0", vals["battery_soc"])
	}
	if vals["cell_voltage_min"] != 3.32 || vals["cell_voltage_max"] != 3.334 || vals["cell_voltage_delta"] != 14 {
		t.Fatalf("unexpected cell stats: %+v", vals)
	}
	if vals["bms_temperature"] != 28.0 || vals["cycle_count"] != 128 {
		t.Fatalf("unexpected temp/cycles: %+v", vals)
	}
}

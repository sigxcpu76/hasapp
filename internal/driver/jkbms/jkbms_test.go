package jkbms

import (
	"encoding/binary"
	"testing"
)

func TestBuildReadAllChecksum(t *testing.T) {
	f := buildReadAllFrame()
	if len(f) != 21 {
		t.Fatalf("len = %d, want 21", len(f))
	}
	chk := binary.BigEndian.Uint32(f[17:21])
	if chk != 0x00000129 {
		t.Fatalf("checksum = 0x%08X, want 0x00000129", chk)
	}
}

func TestParseResponse(t *testing.T) {
	// Build a valid JK BMS response frame with cells, temps, V, I, SOC, switches, FW.
	var tlv []byte
	tlv = append(tlv, 0x79, 6, 1, 0x0C, 0xF8, 2, 0x0D, 0x02) // cell1=3320mV, cell2=3330mV
	tlv = append(tlv, 0x80, 0x00, 32)                        // mosfet 32 C
	tlv = append(tlv, 0x81, 0x00, 24)                        // temp1 24 C
	tlv = append(tlv, 0x82, 0x00, 105)                       // temp2 -5 C
	tlv = append(tlv, 0x83, 0x14, 0xC8)                      // 5320 -> 53.20 V
	tlv = append(tlv, 0x84, 0x85, 0xDC)                      // bit15=1 (charging), 1500 -> +15.00 A
	tlv = append(tlv, 0x85, 86)                              // SOC 86%
	tlv = append(tlv, 0x87, 0x00, 35)                        // 35 cycles
	tlv = append(tlv, 0xAB, 1, 0xAC, 1, 0xAD, 0)             // chg=true, dischg=true, bal=false
	tlv = append(tlv, 0xB7)
	tlv = append(tlv, []byte("JK-B2A24S20P\x00\x00\x00")...)

	// Header(11) + tlv + recordNum(4) + 0x68(1) + checksum(4)
	totalLen := uint16(11 - 2 + len(tlv) + 4 + 1 + 4)
	frame := []byte{0x4E, 0x57, byte(totalLen >> 8), byte(totalLen), 0, 0, 0, 0, 0x06, 0x00, 0x01}
	frame = append(frame, tlv...)
	frame = append(frame, 0, 0, 0, 0, 0x68)
	frame = appendChecksum(frame)

	vals, fw, err := parseResponse(frame)
	if err != nil {
		t.Fatalf("parseResponse: %v", err)
	}
	if fw != "JK-B2A24S20P" {
		t.Fatalf("fw = %q, want JK-B2A24S20P", fw)
	}
	if vals["battery_voltage"] != 53.2 || vals["battery_current"] != 15.0 || vals["battery_soc"] != 86 {
		t.Fatalf("unexpected pack stats: %+v", vals)
	}
	if vals["battery_temperature_2"] != -5 || vals["cell_voltage_delta"] != 10 {
		t.Fatalf("unexpected temp/delta: %+v", vals)
	}
	if vals["charge_mos_enabled"] != true || vals["balancer_enabled"] != false {
		t.Fatalf("unexpected switch states: %+v", vals)
	}
}

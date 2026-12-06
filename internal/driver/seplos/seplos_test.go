package seplos

import (
	"encoding/binary"
	"testing"
)

func TestParseTelemetry(t *testing.T) {
	var buf []byte
	buf = append(buf, 0x00, 0x00) // infoflag, pack 0
	buf = append(buf, 16)         // 16 cells
	for i := range 16 {
		buf = binary.BigEndian.AppendUint16(buf, uint16(3310+i))
	}
	buf = append(buf, 6) // 4 cell temps + ambient + mosfet
	for _, rawT := range []uint16{2951, 2961, 2971, 2981, 2941, 3031} {
		buf = binary.BigEndian.AppendUint16(buf, rawT)
	}
	buf = binary.BigEndian.AppendUint16(buf, uint16(int16(2550))) // +25.50 A
	buf = binary.BigEndian.AppendUint16(buf, 5312)                // 53.12 V
	buf = binary.BigEndian.AppendUint16(buf, 22400)               // 224.00 Ah
	buf = append(buf, 0x0A)                                       // custom byte
	buf = binary.BigEndian.AppendUint16(buf, 28000)               // 280.00 Ah
	buf = binary.BigEndian.AppendUint16(buf, 800)                 // 80.0 %
	buf = binary.BigEndian.AppendUint16(buf, 28000)               // rated Ah
	buf = binary.BigEndian.AppendUint16(buf, 42)                  // cycles
	buf = binary.BigEndian.AppendUint16(buf, 1000)                // 100.0 % SOH
	buf = binary.BigEndian.AppendUint16(buf, 5310)                // 53.10 V port

	vals, err := parseTelemetry(buf)
	if err != nil {
		t.Fatalf("parseTelemetry: %v", err)
	}
	if vals["battery_voltage"] != 53.12 || vals["battery_current"] != 25.5 || vals["battery_soc"] != 80.0 || vals["battery_soh"] != 100.0 {
		t.Fatalf("unexpected values: %+v", vals)
	}
	if vals["mosfet_temperature"] != 30.0 || vals["cell_voltage_delta"] != 15 {
		t.Fatalf("unexpected temp/delta: %+v", vals)
	}
}

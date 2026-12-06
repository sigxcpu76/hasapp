package voltronic

import "testing"

func TestVoltronicCRC16(t *testing.T) {
	// Standard PI30 QPIGS command CRC is 0xB7A9.
	if got := CRC16([]byte("QPIGS")); got != 0xB7A9 {
		t.Fatalf("CRC16(QPIGS) = 0x%04X, want 0xB7A9", got)
	}
	// QPI CRC is 0xBEAC.
	if got := CRC16([]byte("QPI")); got != 0xBEAC {
		t.Fatalf("CRC16(QPI) = 0x%04X, want 0xBEAC", got)
	}
}

func TestPI30EncodeDecodeAndParse(t *testing.T) {
	payload := "(230.1 50.0 230.2 50.0 0800 0650 016 385 53.20 015 085 0038 04.5 312.5 00.00 00000 00010000 00 00 01406 010"
	crc := CRC16([]byte(payload))
	raw := append([]byte(payload), byte(crc>>8), byte(crc&0xFF), '\r')

	got, err := DecodePI30(raw)
	if err != nil {
		t.Fatalf("DecodePI30: %v", err)
	}
	vals := make(map[string]any)
	parsePI30QPIGS(got, vals)

	if vals["grid_voltage"] != 230.1 || vals["load_power"] != 650 || vals["battery_soc"] != 85 || vals["pv1_power"] != 1406 {
		t.Fatalf("unexpected PI30 parsed values: %+v", vals)
	}
}

func TestPI18EncodeDecodeAndParse(t *testing.T) {
	wire := EncodePI18('P', "GS")
	if string(wire[:7]) != "^P005GS" {
		t.Fatalf("EncodePI18 prefix = %q, want ^P005GS", string(wire[:7]))
	}
	body := "^D1062301,500,2300,500,0800,0720,014,528,000,000,000,012,088,036,034,032,1250,0640,3405,3102"
	crc := CRC16([]byte(body))
	raw := append([]byte(body), byte(crc>>8), byte(crc&0xFF), '\r')

	got, err := DecodePI18(raw)
	if err != nil {
		t.Fatalf("DecodePI18: %v", err)
	}
	vals := make(map[string]any)
	parsePI18GS(got, vals)
	if vals["grid_voltage"] != 230.1 || vals["battery_voltage"] != 52.8 || vals["pv1_power"] != 1250 || vals["pv2_power"] != 640 {
		t.Fatalf("unexpected PI18 parsed values: %+v", vals)
	}
}

package victron

import "testing"

func buildValidVEBlock(pairs [][2]string) []byte {
	var buf []byte
	for _, kv := range pairs {
		buf = append(buf, "\r\n"...)
		buf = append(buf, kv[0]...)
		buf = append(buf, '\t')
		buf = append(buf, kv[1]...)
	}
	buf = append(buf, "\r\nChecksum\t"...)
	var sum byte
	for _, b := range buf {
		sum += b
	}
	buf = append(buf, byte(-int(sum)))
	return buf
}

func TestExtractValidBlockAndParseSmartShunt(t *testing.T) {
	block1 := buildValidVEBlock([][2]string{
		{"PID", "0xA389"},
		{"V", "53210"},
		{"I", "-15400"},
		{"P", "-819"},
		{"CE", "-45200"},
		{"SOC", "842"},
		{"TTG", "610"},
		{"Alarm", "OFF"},
		{"AR", "0"},
		{"BMV", "SmartShunt 500A/50mV"},
		{"FW", "0416"},
	})
	block2 := buildValidVEBlock([][2]string{
		{"H1", "-120500"},
		{"H2", "-45200"},
		{"H4", "38"},
		{"H5", "2"},
		{"H6", "-1850000"},
		{"H7", "49100"},
		{"H8", "56200"},
		{"H17", "12450"},
		{"H18", "13120"},
	})

	// Prepend leading partial noise to verify resync.
	stream := append([]byte("partial_garbage\t123"), block1...)
	fields1, ok := extractValidBlock(stream)
	if !ok {
		t.Fatal("failed to extract valid block1")
	}
	fields2, ok := extractValidBlock(block2)
	if !ok {
		t.Fatal("failed to extract valid block2")
	}

	vals := make(map[string]any)
	applyFields(fields1, vals)
	applyFields(fields2, vals)

	if vals["battery_voltage"] != 53.21 || vals["battery_current"] != -15.4 || vals["battery_power"] != -819 {
		t.Fatalf("unexpected live values: %+v", vals)
	}
	if vals["battery_soc"] != 84.2 || vals["consumed_ah"] != -45.2 || vals["time_to_go"] != 610 {
		t.Fatalf("unexpected SOC/CE/TTG: %+v", vals)
	}
	if vals["cycle_count"] != 38 || vals["discharged_energy"] != 124.5 || vals["charged_energy"] != 131.2 {
		t.Fatalf("unexpected history values: %+v", vals)
	}
	if formatFW(fields1["FW"]) != "v4.16" {
		t.Fatalf("formatFW = %q, want v4.16", formatFW(fields1["FW"]))
	}
}

func TestRejectsBadChecksum(t *testing.T) {
	block := buildValidVEBlock([][2]string{{"V", "53000"}})
	block[len(block)-1] ^= 0x01 // corrupt checksum
	if _, ok := extractValidBlock(block); ok {
		t.Fatal("expected corrupted checksum block to be rejected")
	}
}

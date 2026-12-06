package pi17

import (
	"bytes"
	"testing"
	"time"
)

func wrapData(payload string) []byte {
	body := "^D" + pad3(len(payload)+3) + payload
	crc := CRC16([]byte(body))
	out := append([]byte(body), crc[0], crc[1], '\r')
	return out
}

func wrapAck(ok bool) []byte {
	prefix := []byte("^1")
	if !ok {
		prefix = []byte("^0")
	}
	crc := CRC16(prefix)
	return append(prefix, crc[0], crc[1], '\r')
}

func pad3(n int) string {
	return string([]byte{
		byte('0' + (n/100)%10),
		byte('0' + (n/10)%10),
		byte('0' + n%10),
	})
}

func TestBuildQueryAndSet(t *testing.T) {
	cases := []struct {
		got  []byte
		want string
	}{
		{BuildQuery("PI"), "^P003PI\r"},
		{BuildQuery("GS"), "^P003GS\r"},
		{BuildQuery("PS"), "^P003PS\r"},
		{BuildQuery("MOD"), "^P004MOD\r"},
		{BuildQuery("BATS"), "^P005BATS\r"},
		{BuildQuery("FPADJ"), "^P006FPADJ\r"},
		{BuildSet("EDC1"), "^S005EDC1\r"},
		{BuildSet("GPMP010000"), "^S011GPMP010000\r"},
		{BuildSet("MCHGV0552,0546"), "^S015MCHGV0552,0546\r"},
		{BuildSet("FPRADJ1,0100"), "^S013FPRADJ1,0100\r"},
		{BuildSet("BCA0020,010,0535"), "^S017BCA0020,010,0535\r"},
	}
	for _, tc := range cases {
		if string(tc.got) != tc.want {
			t.Errorf("got %q, want %q", string(tc.got), tc.want)
		}
	}
}

func TestCRC16MatchesSolarPowerSample(t *testing.T) {
	// Official SolarPower SECFormat.main() sample: "^D01720221012210848nþ"
	// 'n' = 0x6E, 'þ' (ISO-8859-1) = 0xFE
	crc := CRC16([]byte("^D01720221012210848"))
	if crc != [2]byte{0x6E, 0xFE} {
		t.Fatalf("CRC16 mismatch: got %02X %02X, want 6E FE", crc[0], crc[1])
	}
}

func TestBuildEnergyQueryChecksum(t *testing.T) {
	got := string(BuildEnergyQuery("EY2026"))
	// "^P010EY2026" sum of bytes mod 256
	wantPrefix := "^P010EY2026"
	chk := EnergyChecksum(wantPrefix)
	want := wantPrefix + pad3(int(chk)) + "\r"
	if got != want {
		t.Fatalf("BuildEnergyQuery got %q, want %q", got, want)
	}
}

func TestParseDataResponseAndAck(t *testing.T) {
	payload := "0000,0000,0000,0000,0540,100,+00007,2367,2376,2432,5003,0000,0000,0000,2369,2374,2434,5002,,,,020,023,000,0"
	frame := wrapData(payload)
	got, err := ParseDataResponse(frame, true)
	if err != nil {
		t.Fatalf("ParseDataResponse failed: %v", err)
	}
	if got != payload {
		t.Fatalf("payload mismatch:\ngot:  %s\nwant: %s", got, payload)
	}

	if err := ParseAckResponse(wrapAck(true), true); err != nil {
		t.Fatalf("expected ACK ok, got %v", err)
	}
	if err := ParseAckResponse(wrapAck(false), true); err != ErrCommandRefused {
		t.Fatalf("expected ErrCommandRefused, got %v", err)
	}
}

func TestPowerFactorEncodeDecode(t *testing.T) {
	cases := []struct {
		raw int
		pf  float64
	}{
		{100, 1.00},
		{95, 0.95},
		{90, 0.90},
		{190, -0.90},
		{195, -0.95},
		{199, -0.99},
	}
	for _, tc := range cases {
		if got := DecodePowerFactor(tc.raw); got != tc.pf {
			t.Errorf("DecodePowerFactor(%d) = %.2f, want %.2f", tc.raw, got, tc.pf)
		}
		enc, err := EncodePowerFactor(tc.pf)
		if err != nil || enc != tc.raw {
			t.Errorf("EncodePowerFactor(%.2f) = (%d, %v), want (%d, nil)", tc.pf, enc, err, tc.raw)
		}
	}
}

// mockPort simulates a PI17 inverter for Client tests.
type mockPort struct {
	handler func(req []byte) []byte
	readBuf bytes.Buffer
	sent    [][]byte
}

func (m *mockPort) Open() error                         { return nil }
func (m *mockPort) Close() error                        { return nil }
func (m *mockPort) SetReadTimeout(time.Duration) error  { return nil }
func (m *mockPort) SetWriteTimeout(time.Duration) error { return nil }
func (m *mockPort) FlushInput() error                   { return nil }
func (m *mockPort) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	m.sent = append(m.sent, cp)
	m.readBuf.Reset()
	m.readBuf.Write(m.handler(cp))
	return len(p), nil
}
func (m *mockPort) Read(p []byte) (int, error) {
	return m.readBuf.Read(p)
}

func TestClientRealMPI10KTraces(t *testing.T) {
	mp := &mockPort{
		handler: func(req []byte) []byte {
			switch string(req) {
			case "^P003GS\r":
				return wrapData("0000,0000,0000,0000,0540,100,+00007,2367,2376,2432,5003,0000,0000,0000,2369,2374,2434,5002,,,,020,023,000,0")
			case "^P003PS\r":
				return wrapData("00000,00000,,+00485,+00546,+00104,+01135,0472,0531,0058,01061,0543,0570,0072,01185,017,1,0,0,1,1,1")
			case "^P005BATS\r":
				return wrapData("2000,0576,0576,0010,010,0539,0480,0490,0515,0530,1,,,1,0535,000,0100,0010")
			case "^S013FPRADJ0,0150\r":
				return wrapAck(true)
			default:
				return wrapAck(false)
			}
		},
	}

	c := NewClient(mp, nil, ClientOptions{VerifyCRC: true})

	gs, err := c.QueryGeneralStatus()
	if err != nil {
		t.Fatalf("QueryGeneralStatus: %v", err)
	}
	if gs.BatteryVoltage != 54.0 || gs.BatteryCapacity != 100 || gs.BatteryCurrent != 0.7 {
		t.Errorf("unexpected GS battery values: %+v", gs)
	}
	if gs.ACOutputCurrentR != nil {
		t.Errorf("expected nil ACOutputCurrentR for empty field, got %v", *gs.ACOutputCurrentR)
	}

	ps, err := c.QueryPowerStatus()
	if err != nil {
		t.Fatalf("QueryPowerStatus: %v", err)
	}
	if ps.BatteryPower != nil {
		t.Errorf("expected nil BatteryPower for empty field, got %v", *ps.BatteryPower)
	}
	if ps.ACInputTotalActivePower != 1135 || ps.ACOutputTotalActivePower != 1061 {
		t.Errorf("unexpected PS power values: %+v", ps)
	}

	bats, err := c.QueryBatterySettings()
	if err != nil {
		t.Fatalf("QueryBatterySettings: %v", err)
	}
	if bats.MaxChargeCurrent != 200.0 || bats.ConstantChargeVoltage != 57.6 || bats.BatteryType != "Li-Fe" || bats.MaxDischargeCurrentHybrid != 10 {
		t.Errorf("unexpected BATS values: %+v", bats)
	}

	if err := c.SetFeedPowerCalibration("R", -150); err != nil {
		t.Fatalf("SetFeedPowerCalibration: %v", err)
	}
}

func TestSolarCurrentScale(t *testing.T) {
	mp := &mockPort{
		handler: func(req []byte) []byte {
			if string(req) == "^P003GS\r" {
				return wrapData("3500,3400,1000,0525,0540,100,+00007,2367,2376,2432,5003,0000,0000,0000,2369,2374,2434,5002,,,,020,023,000,0")
			}
			return wrapAck(false)
		},
	}

	cDefault := NewClient(mp, nil, ClientOptions{VerifyCRC: true})
	gs, err := cDefault.QueryGeneralStatus()
	if err != nil {
		t.Fatalf("QueryGeneralStatus default: %v", err)
	}
	if gs.SolarInputCurrent1 != 10.0 || gs.SolarInputCurrent2 != 5.25 {
		t.Errorf("default scale got (%v, %v), want (10, 5.25)", gs.SolarInputCurrent1, gs.SolarInputCurrent2)
	}

	cCustom := NewClient(mp, nil, ClientOptions{VerifyCRC: true, SolarCurrentScale: 0.1})
	gs, err = cCustom.QueryGeneralStatus()
	if err != nil {
		t.Fatalf("QueryGeneralStatus custom: %v", err)
	}
	if gs.SolarInputCurrent1 != 100.0 || gs.SolarInputCurrent2 != 52.5 {
		t.Errorf("0.1 scale got (%v, %v), want (100, 52.5)", gs.SolarInputCurrent1, gs.SolarInputCurrent2)
	}
}

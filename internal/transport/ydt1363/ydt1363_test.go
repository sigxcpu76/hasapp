package ydt1363

import "testing"

func TestEncodeDecodeKnownPylontechFrame(t *testing.T) {
	// Standard Pylontech RS485 analog request for pack 0x02: ~20024642E00202FD33\r
	wire := Encode(Frame{
		Ver:  0x20,
		Adr:  0x02,
		CID1: 0x46,
		CID2: 0x42,
		Info: []byte{0x02},
	})
	want := "~20024642E00202FD33\r"
	if string(wire) != want {
		t.Fatalf("Encode = %q, want %q", string(wire), want)
	}

	got, err := Decode(wire)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if got.Ver != 0x20 || got.Adr != 0x02 || got.CID1 != 0x46 || got.CID2 != 0x42 || len(got.Info) != 1 || got.Info[0] != 0x02 {
		t.Fatalf("unexpected decoded frame: %+v", got)
	}
}

func TestDecodeRejectsBadChecksum(t *testing.T) {
	if _, err := Decode([]byte("~20024642E00202FD34\r")); err == nil {
		t.Fatal("expected checksum error")
	}
}

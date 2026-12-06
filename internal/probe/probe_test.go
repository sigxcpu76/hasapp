package probe

import (
	"testing"

	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

func TestCandidatesForPort(t *testing.T) {
	hidCands := candidatesForPort(serial.PortInfo{Path: "/dev/hidraw0", Kind: "hidraw"})
	if len(hidCands) != 3 {
		t.Fatalf("expected 3 hidraw candidates (PI30/PI18/PI17), got %d", len(hidCands))
	}
	for _, c := range hidCands {
		if c.connType != model.ConnHIDRaw {
			t.Fatalf("expected ConnHIDRaw, got %q", c.connType)
		}
	}

	serCands := candidatesForPort(serial.PortInfo{Path: "/dev/ttyUSB0", Kind: "serial"})
	if len(serCands) < 10 {
		t.Fatalf("expected >= 10 serial candidates, got %d", len(serCands))
	}
}

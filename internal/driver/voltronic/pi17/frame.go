package pi17

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

var (
	ErrCommandRefused = errors.New("pi17: command refused (^0)")
	ErrInvalidFrame   = errors.New("pi17: invalid response frame")
	ErrCRCMismatch    = errors.New("pi17: CRC mismatch")
	ErrTimeout        = errors.New("pi17: read timeout")
)

// BuildQuery formats a PI17 query command: ^Pnnn<body>\r
// where nnn = len(body) + 1 (includes trailing \r).
func BuildQuery(body string) []byte {
	return []byte(fmt.Sprintf("^P%03d%s\r", len(body)+1, body))
}

// BuildSet formats a PI17 set command: ^Snnn<body>\r
// where nnn = len(body) + 1 (includes trailing \r).
func BuildSet(body string) []byte {
	return []byte(fmt.Sprintf("^S%03d%s\r", len(body)+1, body))
}

// BuildEnergyQuery formats an energy history query whose body needs a 3-digit
// low-8-bit ASCII checksum appended (e.g. "EY2026" -> "^P010EY2026nnn\r").
func BuildEnergyQuery(bodyWithoutChecksum string) []byte {
	// Total length after ^Pnnn is len(bodyWithoutChecksum) + 3 (nnn) + 1 (\r).
	totalLen := len(bodyWithoutChecksum) + 4
	prefix := fmt.Sprintf("^P%03d%s", totalLen, bodyWithoutChecksum)
	chk := EnergyChecksum(prefix)
	return []byte(fmt.Sprintf("%s%03d\r", prefix, chk))
}

// ParseDataResponse validates a ^Dnnn<payload><CRC1><CRC2> response (without trailing \r)
// and returns the inner payload string.
func ParseDataResponse(raw []byte, verifyCRC bool) (string, error) {
	raw = bytes.TrimSuffix(raw, []byte{'\r'})
	if len(raw) < 2 {
		return "", fmt.Errorf("%w: too short (%d bytes)", ErrInvalidFrame, len(raw))
	}
	if bytes.HasPrefix(raw, []byte("^0")) {
		return "", ErrCommandRefused
	}
	if !bytes.HasPrefix(raw, []byte("^D")) {
		return "", fmt.Errorf("%w: unexpected prefix %q", ErrInvalidFrame, string(raw[:min(len(raw), 5)]))
	}
	if len(raw) < 7 {
		return "", fmt.Errorf("%w: data frame too short (%d bytes)", ErrInvalidFrame, len(raw))
	}

	declaredLen, err := strconv.Atoi(string(raw[2:5]))
	if err != nil {
		return "", fmt.Errorf("%w: invalid length %q", ErrInvalidFrame, string(raw[2:5]))
	}

	// Declared length nnn = len(payload) + 2 (CRC) + 1 (\r).
	// Without trailing \r, total raw bytes = 5 ("^Dnnn") + (nnn - 1) = nnn + 4.
	expectedRawLen := declaredLen + 4
	if len(raw) != expectedRawLen {
		return "", fmt.Errorf("%w: length mismatch (declared nnn=%d expects %d bytes, got %d)",
			ErrInvalidFrame, declaredLen, expectedRawLen, len(raw))
	}

	payloadEnd := len(raw) - 2
	if verifyCRC {
		gotCRC := [2]byte{raw[payloadEnd], raw[payloadEnd+1]}
		wantCRC := CRC16(raw[:payloadEnd])
		if gotCRC != wantCRC {
			return "", fmt.Errorf("%w: got %02X%02X, want %02X%02X",
				ErrCRCMismatch, gotCRC[0], gotCRC[1], wantCRC[0], wantCRC[1])
		}
	}

	return string(raw[5:payloadEnd]), nil
}

// ParseAckResponse validates a ^1<CRC><cr> (accept) or ^0<CRC><cr> (refuse) response.
func ParseAckResponse(raw []byte, verifyCRC bool) error {
	raw = bytes.TrimSuffix(raw, []byte{'\r'})
	if len(raw) < 2 {
		return fmt.Errorf("%w: ack too short (%d bytes)", ErrInvalidFrame, len(raw))
	}
	if verifyCRC && len(raw) >= 4 {
		gotCRC := [2]byte{raw[2], raw[3]}
		wantCRC := CRC16(raw[:2])
		if gotCRC != wantCRC {
			return fmt.Errorf("%w: ack CRC got %02X%02X, want %02X%02X",
				ErrCRCMismatch, gotCRC[0], gotCRC[1], wantCRC[0], wantCRC[1])
		}
	}
	if bytes.HasPrefix(raw, []byte("^1")) {
		return nil
	}
	if bytes.HasPrefix(raw, []byte("^0")) {
		return ErrCommandRefused
	}
	return fmt.Errorf("%w: unexpected ack %q", ErrInvalidFrame, string(raw))
}

// SplitFields splits a comma-separated PI17 payload.
func SplitFields(payload string) []string {
	return strings.Split(payload, ",")
}

func parseOptInt(fields []string, idx int) (int, bool) {
	if idx >= len(fields) {
		return 0, false
	}
	s := strings.TrimSpace(fields[idx])
	if s == "" {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseIntDefault(fields []string, idx int) int {
	v, _ := parseOptInt(fields, idx)
	return v
}

func parseOptFloatScaled(fields []string, idx int, scale float64) *float64 {
	v, ok := parseOptInt(fields, idx)
	if !ok {
		return nil
	}
	f := math.Round(float64(v)*scale*10000) / 10000
	return &f
}

func parseFloatScaled(fields []string, idx int, scale float64) float64 {
	v, _ := parseOptInt(fields, idx)
	return math.Round(float64(v)*scale*10000) / 10000
}

func parseOptBool(fields []string, idx int) (bool, bool) {
	v, ok := parseOptInt(fields, idx)
	if !ok {
		return false, false
	}
	return v != 0, true
}

func parseBool(fields []string, idx int) bool {
	v, _ := parseOptBool(fields, idx)
	return v
}

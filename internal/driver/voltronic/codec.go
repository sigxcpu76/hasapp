package voltronic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	gserial "go.bug.st/serial"

	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/hidraw"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

// Transport abstracts serial and USB-HID CR-terminated frame exchange for Voltronic inverters.
type Transport interface {
	Transact(ctx context.Context, frame []byte) ([]byte, error)
	Close() error
}

type serialTransport struct {
	busMu   *sync.Mutex
	port    gserial.Port
	timeout time.Duration
	closed  bool
}

func openTransport(cfg model.ConnectionConfig, defaultBaud int) (Transport, error) {
	switch cfg.Type {
	case model.ConnHIDRaw:
		return hidraw.Open(cfg.Address, cfg.Timeout())
	case model.ConnSerial:
		port, err := serial.Open(cfg, defaultBaud)
		if err != nil {
			return nil, err
		}
		return &serialTransport{
			busMu:   serial.DefaultBusLocker.Lock(cfg.Address),
			port:    port,
			timeout: cfg.Timeout(),
		}, nil
	default:
		return nil, fmt.Errorf("voltronic does not support connection type %q", cfg.Type)
	}
}

func (s *serialTransport) Close() error {
	s.busMu.Lock()
	defer s.busMu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.port.Close()
}

func (s *serialTransport) Transact(ctx context.Context, frame []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.busMu.Lock()
	defer s.busMu.Unlock()
	if s.closed {
		return nil, errors.New("voltronic serial: closed")
	}

	_ = s.port.ResetInputBuffer()
	if _, err := s.port.Write(frame); err != nil {
		return nil, fmt.Errorf("voltronic serial write: %w", err)
	}

	deadline := time.Now().Add(s.timeout)
	var out bytes.Buffer
	tmp := make([]byte, 64)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("voltronic serial timeout after %d bytes", out.Len())
		}
		n, err := s.port.Read(tmp)
		if n > 0 {
			for _, b := range tmp[:n] {
				out.WriteByte(b)
				if b == '\r' {
					return out.Bytes(), nil
				}
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("voltronic serial read: %w", err)
		}
		if n == 0 {
			return nil, fmt.Errorf("voltronic serial timeout after %d bytes", out.Len())
		}
		if out.Len() > 1024 {
			return nil, errors.New("voltronic serial: response exceeded 1024 bytes")
		}
	}
}

// CRC16 computes Voltronic's modified XMODEM CRC-16 (poly 0x1021, init 0x0000).
// Per Voltronic spec, CRC bytes matching 0x0A ('\n'), 0x0D ('\r'), or 0x28 ('(') are incremented by 1.
func CRC16(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	hi := byte(crc >> 8)
	lo := byte(crc & 0xFF)
	if hi == 0x0A || hi == 0x0D || hi == 0x28 {
		hi++
	}
	if lo == 0x0A || lo == 0x0D || lo == 0x28 {
		lo++
	}
	return (uint16(hi) << 8) | uint16(lo)
}

// EncodePI30 builds: <cmd><crcHi><crcLo>\r
func EncodePI30(cmd string) []byte {
	crc := CRC16([]byte(cmd))
	out := make([]byte, 0, len(cmd)+3)
	out = append(out, cmd...)
	out = append(out, byte(crc>>8), byte(crc&0xFF), '\r')
	return out
}

// DecodePI30 validates a PI30 response `(<payload><crcHi><crcLo>\r` and returns payload.
func DecodePI30(raw []byte) (string, error) {
	if len(raw) < 4 || raw[0] != '(' || raw[len(raw)-1] != '\r' {
		return "", fmt.Errorf("pi30: malformed frame %q", string(raw))
	}
	body := raw[:len(raw)-3]
	gotCRC := (uint16(raw[len(raw)-3]) << 8) | uint16(raw[len(raw)-2])
	wantCRC := CRC16(body)
	if gotCRC != wantCRC {
		return "", fmt.Errorf("pi30: CRC mismatch (want 0x%04X, got 0x%04X)", wantCRC, gotCRC)
	}
	payload := string(body[1:]) // strip leading '('
	if payload == "NAK" {
		return "", errors.New("pi30: inverter returned NAK")
	}
	return payload, nil
}

// EncodePI18 builds: ^P<len3><cmd><crcHi><crcLo>\r (or ^S for set commands).
// In PI18, len3 = len(cmd) + 3 (2 CRC bytes + 1 CR byte).
func EncodePI18(prefix byte, cmd string) []byte {
	hdr := fmt.Sprintf("^%c%03d%s", prefix, len(cmd)+3, cmd)
	crc := CRC16([]byte(hdr))
	out := make([]byte, 0, len(hdr)+3)
	out = append(out, hdr...)
	out = append(out, byte(crc>>8), byte(crc&0xFF), '\r')
	return out
}

// DecodePI18 validates `^D<len3><data><crc><\r>` or `^1`/`^0` ACK/NAK frames.
func DecodePI18(raw []byte) (string, error) {
	if len(raw) < 5 || raw[0] != '^' || raw[len(raw)-1] != '\r' {
		return "", fmt.Errorf("pi18: malformed frame %q", string(raw))
	}
	body := raw[:len(raw)-3]
	gotCRC := (uint16(raw[len(raw)-3]) << 8) | uint16(raw[len(raw)-2])
	wantCRC := CRC16(body)
	if gotCRC != wantCRC {
		return "", fmt.Errorf("pi18: CRC mismatch (want 0x%04X, got 0x%04X)", wantCRC, gotCRC)
	}
	switch body[1] {
	case '1':
		return "ACK", nil
	case '0':
		return "", errors.New("pi18: inverter returned NAK (^0)")
	case 'D':
		if len(body) < 5 {
			return "", errors.New("pi18: short data frame")
		}
		return string(body[5:]), nil
	default:
		return "", fmt.Errorf("pi18: unexpected response type ^%c", body[1])
	}
}

// EncodePI17 builds: ^P<len3><cmd>\r (or ^S for set commands).
// In PI17 (InfiniSolar / MPI Hybrid), queries and sets do not append CRC; len3 = len(cmd) + 1.
func EncodePI17(prefix byte, cmd string) []byte {
	return []byte(fmt.Sprintf("^%c%03d%s\r", prefix, len(cmd)+1, cmd))
}

// DecodePI17 parses `^D<len3><data>[<crc2>]\r` or `^1`/`^0` ACK/NAK responses.
func DecodePI17(raw []byte) (string, error) {
	if len(raw) < 3 || raw[0] != '^' || raw[len(raw)-1] != '\r' {
		return "", fmt.Errorf("pi17: malformed frame %q", string(raw))
	}
	inner := raw[:len(raw)-1] // strip trailing '\r'
	switch inner[1] {
	case '1':
		return "ACK", nil
	case '0':
		return "", errors.New("pi17: inverter returned NAK (^0)")
	case 'D':
		if len(inner) < 5 {
			return "", errors.New("pi17: short data frame")
		}
		// Some PI17 firmwares include a 2-byte Voltronic CRC before '\r'.
		if len(inner) >= 7 {
			bodyNoCRC := inner[:len(inner)-2]
			gotCRC := (uint16(inner[len(inner)-2]) << 8) | uint16(inner[len(inner)-1])
			if gotCRC == CRC16(bodyNoCRC) {
				return string(bodyNoCRC[5:]), nil
			}
		}
		return string(inner[5:]), nil
	default:
		return "", fmt.Errorf("pi17: unexpected response type ^%c", inner[1])
	}
}

func parseScaledFloat(s string, scale float64, prec int) (float64, bool) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, false
	}
	pow := math.Pow(10, float64(prec))
	return math.Round(v*scale*pow) / pow, true
}

func parseIntVal(s string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return v, true
}

func roundTo(v float64, prec int) float64 {
	pow := math.Pow(10, float64(prec))
	return math.Round(v*pow) / pow
}

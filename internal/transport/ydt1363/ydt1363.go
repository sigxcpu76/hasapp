package ydt1363

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	gserial "go.bug.st/serial"

	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

// Frame represents a decoded YD/T 1363.3 ASCII-hex BMS protocol frame
// (used by Pylontech RS485 and Seplos v2 RS485).
type Frame struct {
	Ver  byte
	Adr  byte
	CID1 byte
	CID2 byte // Command ID in request, Return Code (RTN) in response (0x00 = normal)
	Info []byte
}

// LengthField computes the 16-bit LENGTH field: upper 4 bits = LCHKSUM, lower 12 bits = LENID.
// LENID is the number of ASCII hex characters in INFO (2 * len(infoBytes)).
func LengthField(infoHexLen int) uint16 {
	lenID := uint16(infoHexLen & 0x0FFF)
	if lenID == 0 {
		return 0
	}
	n1 := (lenID >> 8) & 0x0F
	n2 := (lenID >> 4) & 0x0F
	n3 := lenID & 0x0F
	lchksum := ((^(n1 + n2 + n3) + 1) & 0x0F)
	return (lchksum << 12) | lenID
}

// Checksum computes the 16-bit two's complement of the sum of all ASCII payload bytes.
func Checksum(asciiPayload []byte) uint16 {
	var sum uint32
	for _, b := range asciiPayload {
		sum += uint32(b)
	}
	return uint16((^sum + 1) & 0xFFFF)
}

// Encode serializes a Frame into wire format: ~<VER><ADR><CID1><CID2><LENGTH><INFO><CHKSUM>\r
func Encode(f Frame) []byte {
	infoHex := strings.ToUpper(hex.EncodeToString(f.Info))
	length := LengthField(len(infoHex))
	body := fmt.Sprintf("%02X%02X%02X%02X%04X%s", f.Ver, f.Adr, f.CID1, f.CID2, length, infoHex)
	chk := Checksum([]byte(body))
	return []byte(fmt.Sprintf("~%s%04X\r", body, chk))
}

// Decode validates SOI ('~'), EOI ('\r'), LCHKSUM, and 16-bit CHKSUM, returning the parsed Frame.
func Decode(raw []byte) (Frame, error) {
	start := bytes.IndexByte(raw, '~')
	if start < 0 {
		return Frame{}, errors.New("ydt1363: missing '~' start marker")
	}
	raw = raw[start:]
	end := bytes.IndexByte(raw, '\r')
	if end < 0 {
		return Frame{}, errors.New("ydt1363: missing CR end marker")
	}
	// Strip '~' and '\r'.
	inner := raw[1:end]
	if len(inner) < 16 {
		return Frame{}, fmt.Errorf("ydt1363: frame too short (%d chars)", len(inner))
	}

	body := inner[:len(inner)-4]
	gotChk, err := strconv.ParseUint(string(inner[len(inner)-4:]), 16, 16)
	if err != nil {
		return Frame{}, fmt.Errorf("ydt1363: invalid checksum hex: %w", err)
	}
	wantChk := Checksum(body)
	if uint16(gotChk) != wantChk {
		return Frame{}, fmt.Errorf("ydt1363: checksum mismatch (want %04X, got %04X)", wantChk, gotChk)
	}

	hdrBytes, err := hex.DecodeString(string(body[:12]))
	if err != nil {
		return Frame{}, fmt.Errorf("ydt1363: invalid header hex: %w", err)
	}
	lenField := (uint16(hdrBytes[4]) << 8) | uint16(hdrBytes[5])
	lenID := int(lenField & 0x0FFF)
	if lenField != LengthField(lenID) {
		return Frame{}, fmt.Errorf("ydt1363: invalid LCHKSUM in length field %04X", lenField)
	}

	infoHex := body[12:]
	if len(infoHex) != lenID {
		return Frame{}, fmt.Errorf("ydt1363: info length mismatch (want %d, got %d)", lenID, len(infoHex))
	}
	infoBytes, err := hex.DecodeString(string(infoHex))
	if err != nil {
		return Frame{}, fmt.Errorf("ydt1363: invalid info hex: %w", err)
	}

	return Frame{
		Ver:  hdrBytes[0],
		Adr:  hdrBytes[1],
		CID1: hdrBytes[2],
		CID2: hdrBytes[3],
		Info: infoBytes,
	}, nil
}

// Client handles serial request/response transactions for YD/T 1363.3 BMS devices.
type Client struct {
	busMu   *sync.Mutex
	port    gserial.Port
	timeout time.Duration
	closed  bool
}

// Open opens a serial port for YD/T 1363.3 communication.
func Open(cfg model.ConnectionConfig, defaultBaud int) (*Client, error) {
	port, err := serial.Open(cfg, defaultBaud)
	if err != nil {
		return nil, err
	}
	return &Client{
		busMu:   serial.DefaultBusLocker.Lock(cfg.Address),
		port:    port,
		timeout: cfg.Timeout(),
	}, nil
}

// Close closes the underlying serial port.
func (c *Client) Close() error {
	c.busMu.Lock()
	defer c.busMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.port.Close()
}

// Exchange encodes req, writes it to the RS485 bus, and reads and decodes the response Frame.
func (c *Client) Exchange(ctx context.Context, req Frame) (Frame, error) {
	if err := ctx.Err(); err != nil {
		return Frame{}, err
	}
	c.busMu.Lock()
	defer c.busMu.Unlock()
	if c.closed {
		return Frame{}, errors.New("ydt1363: client closed")
	}

	_ = c.port.ResetInputBuffer()
	wire := Encode(req)
	if _, err := c.port.Write(wire); err != nil {
		return Frame{}, fmt.Errorf("ydt1363 write: %w", err)
	}

	deadline := time.Now().Add(c.timeout)
	var buf bytes.Buffer
	tmp := make([]byte, 128)
	for {
		if err := ctx.Err(); err != nil {
			return Frame{}, err
		}
		if time.Now().After(deadline) {
			return Frame{}, fmt.Errorf("ydt1363 read timeout (%d bytes received)", buf.Len())
		}
		n, err := c.port.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
			if bytes.Contains(buf.Bytes(), []byte{'\r'}) && bytes.Contains(buf.Bytes(), []byte{'~'}) {
				resp, decErr := Decode(buf.Bytes())
				if decErr != nil {
					return Frame{}, decErr
				}
				if resp.CID2 != 0x00 {
					return resp, fmt.Errorf("ydt1363: device returned error code RTN=0x%02X", resp.CID2)
				}
				return resp, nil
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return Frame{}, fmt.Errorf("ydt1363 read: %w", err)
		}
		if n == 0 {
			return Frame{}, fmt.Errorf("ydt1363 read timeout (%d bytes received)", buf.Len())
		}
		if buf.Len() > 2048 {
			return Frame{}, errors.New("ydt1363: response exceeded 2048 bytes")
		}
	}
}

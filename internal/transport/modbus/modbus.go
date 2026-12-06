package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	gserial "go.bug.st/serial"

	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

const (
	fcReadHoldingRegisters   uint8 = 0x03
	fcReadInputRegisters     uint8 = 0x04
	fcWriteSingleRegister    uint8 = 0x06
	fcWriteMultipleRegisters uint8 = 0x10
)

// Client is the minimal Modbus register interface used by inverter and BMS drivers.
type Client interface {
	ReadHoldingRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error)
	ReadInputRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error)
	WriteSingleRegister(ctx context.Context, slaveID uint8, addr, val uint16) error
	WriteMultipleRegisters(ctx context.Context, slaveID uint8, addr uint16, vals []uint16) error
	Close() error
}

// ExceptionError represents a Modbus protocol exception response from a slave.
type ExceptionError struct {
	FunctionCode uint8
	Code         uint8
}

func (e *ExceptionError) Error() string {
	return fmt.Sprintf("modbus exception: fc=0x%02X code=0x%02X", e.FunctionCode, e.Code)
}

// CRC16 computes the standard Modbus RTU CRC-16/IBM (poly 0xA001, init 0xFFFF).
func CRC16(data []byte) uint16 {
	var crc uint16 = 0xFFFF
	for _, b := range data {
		crc ^= uint16(b)
		for range 8 {
			if crc&0x0001 != 0 {
				crc = (crc >> 1) ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// NewClient constructs a Modbus RTU (serial) or Modbus TCP client from ConnectionConfig.
func NewClient(cfg model.ConnectionConfig, defaultBaud int) (Client, error) {
	switch cfg.Type {
	case model.ConnSerial:
		return NewRTUClient(cfg, defaultBaud)
	case model.ConnTCP:
		return NewTCPClient(cfg), nil
	default:
		return nil, fmt.Errorf("modbus does not support connection type %q", cfg.Type)
	}
}

// rtuConn abstracts serial.Port so RTU framing can be tested without hardware.
type rtuConn interface {
	io.ReadWriteCloser
	ResetInputBuffer() error
}

// RTUClient implements Modbus RTU over a serial line.
type RTUClient struct {
	busMu   *sync.Mutex
	conn    rtuConn
	timeout time.Duration
	closed  bool
}

// NewRTUClient opens a serial port and wraps it in a Modbus RTU client.
func NewRTUClient(cfg model.ConnectionConfig, defaultBaud int) (*RTUClient, error) {
	port, err := serial.Open(cfg, defaultBaud)
	if err != nil {
		return nil, err
	}
	return &RTUClient{
		busMu:   serial.DefaultBusLocker.Lock(cfg.Address),
		conn:    port,
		timeout: cfg.Timeout(),
	}, nil
}

func (c *RTUClient) Close() error {
	c.busMu.Lock()
	defer c.busMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.conn.Close()
}

func (c *RTUClient) ReadHoldingRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error) {
	return c.readRegisters(ctx, slaveID, fcReadHoldingRegisters, addr, qty)
}

func (c *RTUClient) ReadInputRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error) {
	return c.readRegisters(ctx, slaveID, fcReadInputRegisters, addr, qty)
}

func (c *RTUClient) readRegisters(ctx context.Context, slaveID, fc uint8, addr, qty uint16) ([]uint16, error) {
	if qty == 0 || qty > 125 {
		return nil, fmt.Errorf("invalid register quantity %d", qty)
	}
	pdu := make([]byte, 5)
	pdu[0] = fc
	binary.BigEndian.PutUint16(pdu[1:3], addr)
	binary.BigEndian.PutUint16(pdu[3:5], qty)

	resp, err := c.transact(ctx, slaveID, pdu, int(2+qty*2))
	if err != nil {
		return nil, err
	}
	if len(resp) < 2 {
		return nil, errors.New("modbus rtu: short read response")
	}
	byteCount := int(resp[1])
	if byteCount != int(qty)*2 || len(resp) != 2+byteCount {
		return nil, fmt.Errorf("modbus rtu: unexpected byte count %d for %d registers", byteCount, qty)
	}
	return bytesToRegs(resp[2:]), nil
}

func (c *RTUClient) WriteSingleRegister(ctx context.Context, slaveID uint8, addr, val uint16) error {
	pdu := make([]byte, 5)
	pdu[0] = fcWriteSingleRegister
	binary.BigEndian.PutUint16(pdu[1:3], addr)
	binary.BigEndian.PutUint16(pdu[3:5], val)

	resp, err := c.transact(ctx, slaveID, pdu, 5)
	if err != nil {
		return err
	}
	if len(resp) != 5 || binary.BigEndian.Uint16(resp[1:3]) != addr || binary.BigEndian.Uint16(resp[3:5]) != val {
		return errors.New("modbus rtu: write single echo mismatch")
	}
	return nil
}

func (c *RTUClient) WriteMultipleRegisters(ctx context.Context, slaveID uint8, addr uint16, vals []uint16) error {
	if len(vals) == 0 || len(vals) > 123 {
		return fmt.Errorf("invalid write register count %d", len(vals))
	}
	pdu := make([]byte, 6+len(vals)*2)
	pdu[0] = fcWriteMultipleRegisters
	binary.BigEndian.PutUint16(pdu[1:3], addr)
	binary.BigEndian.PutUint16(pdu[3:5], uint16(len(vals)))
	pdu[5] = uint8(len(vals) * 2)
	for i, v := range vals {
		binary.BigEndian.PutUint16(pdu[6+i*2:8+i*2], v)
	}

	resp, err := c.transact(ctx, slaveID, pdu, 5)
	if err != nil {
		return err
	}
	if len(resp) != 5 || binary.BigEndian.Uint16(resp[1:3]) != addr || binary.BigEndian.Uint16(resp[3:5]) != uint16(len(vals)) {
		return errors.New("modbus rtu: write multiple echo mismatch")
	}
	return nil
}

// transact sends [slaveID | pdu | CRC16] and reads the matching RTU response PDU.
func (c *RTUClient) transact(ctx context.Context, slaveID uint8, pdu []byte, expectedPDULen int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.busMu.Lock()
	defer c.busMu.Unlock()

	if c.closed {
		return nil, errors.New("modbus rtu: client closed")
	}

	// Flush any stale bytes left on the RS485 bus before transmitting.
	_ = c.conn.ResetInputBuffer()

	frame := make([]byte, 1+len(pdu)+2)
	frame[0] = slaveID
	copy(frame[1:], pdu)
	crc := CRC16(frame[:1+len(pdu)])
	binary.LittleEndian.PutUint16(frame[1+len(pdu):], crc)

	if _, err := c.conn.Write(frame); err != nil {
		return nil, fmt.Errorf("modbus rtu write: %w", err)
	}

	// Read header first (slaveID + functionCode) so exception frames (5 bytes total) return immediately.
	hdr := make([]byte, 2)
	if err := readFullWithDeadline(ctx, c.conn, hdr, c.timeout); err != nil {
		return nil, fmt.Errorf("modbus rtu read header: %w", err)
	}
	if hdr[0] != slaveID {
		return nil, fmt.Errorf("modbus rtu: slave mismatch (want %d, got %d)", slaveID, hdr[0])
	}

	fc := pdu[0]
	if hdr[1] == fc|0x80 {
		rest := make([]byte, 3) // exception code + 2B CRC
		if err := readFullWithDeadline(ctx, c.conn, rest, c.timeout); err != nil {
			return nil, fmt.Errorf("modbus rtu read exception: %w", err)
		}
		raw := append(hdr, rest...)
		if err := verifyRTUCRC(raw); err != nil {
			return nil, err
		}
		return nil, &ExceptionError{FunctionCode: fc, Code: rest[0]}
	}
	if hdr[1] != fc {
		return nil, fmt.Errorf("modbus rtu: function mismatch (want 0x%02X, got 0x%02X)", fc, hdr[1])
	}

	// Read remaining PDU bytes + 2B CRC.
	remLen := (expectedPDULen - 1) + 2
	rem := make([]byte, remLen)
	if err := readFullWithDeadline(ctx, c.conn, rem, c.timeout); err != nil {
		return nil, fmt.Errorf("modbus rtu read body: %w", err)
	}
	raw := make([]byte, 0, 2+remLen)
	raw = append(raw, hdr...)
	raw = append(raw, rem...)

	if err := verifyRTUCRC(raw); err != nil {
		return nil, err
	}

	// Brief silent interval for RS485 transceiver turnaround.
	time.Sleep(5 * time.Millisecond)

	return raw[1 : len(raw)-2], nil
}

func verifyRTUCRC(frame []byte) error {
	if len(frame) < 4 {
		return errors.New("modbus rtu: frame too short")
	}
	want := CRC16(frame[:len(frame)-2])
	got := binary.LittleEndian.Uint16(frame[len(frame)-2:])
	if want != got {
		return fmt.Errorf("modbus rtu: CRC mismatch (want 0x%04X, got 0x%04X)", want, got)
	}
	return nil
}

func readFullWithDeadline(ctx context.Context, r io.Reader, buf []byte, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	off := 0
	for off < len(buf) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("read timeout after %d/%d bytes", off, len(buf))
		}
		n, err := r.Read(buf[off:])
		off += n
		if err != nil {
			if errors.Is(err, io.EOF) && off < len(buf) {
				return fmt.Errorf("unexpected EOF after %d/%d bytes", off, len(buf))
			}
			return err
		}
		if n == 0 {
			return fmt.Errorf("read timeout after %d/%d bytes", off, len(buf))
		}
	}
	return nil
}

// TCPClient implements Modbus TCP (MBAP framing) with lazy connect and auto-reconnect.
type TCPClient struct {
	mu      sync.Mutex
	addr    string
	timeout time.Duration
	conn    net.Conn
	txID    atomic.Uint32
}

// NewTCPClient creates a Modbus TCP client targeting cfg.Address (host:port).
func NewTCPClient(cfg model.ConnectionConfig) *TCPClient {
	return &TCPClient{
		addr:    cfg.Address,
		timeout: cfg.Timeout(),
	}
}

func (c *TCPClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn != nil {
		err := c.conn.Close()
		c.conn = nil
		return err
	}
	return nil
}

func (c *TCPClient) ReadHoldingRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error) {
	return c.readRegisters(ctx, slaveID, fcReadHoldingRegisters, addr, qty)
}

func (c *TCPClient) ReadInputRegisters(ctx context.Context, slaveID uint8, addr, qty uint16) ([]uint16, error) {
	return c.readRegisters(ctx, slaveID, fcReadInputRegisters, addr, qty)
}

func (c *TCPClient) readRegisters(ctx context.Context, slaveID, fc uint8, addr, qty uint16) ([]uint16, error) {
	if qty == 0 || qty > 125 {
		return nil, fmt.Errorf("invalid register quantity %d", qty)
	}
	pdu := make([]byte, 5)
	pdu[0] = fc
	binary.BigEndian.PutUint16(pdu[1:3], addr)
	binary.BigEndian.PutUint16(pdu[3:5], qty)

	resp, err := c.transact(ctx, slaveID, pdu)
	if err != nil {
		return nil, err
	}
	if len(resp) < 2 || int(resp[1]) != int(qty)*2 || len(resp) != 2+int(resp[1]) {
		return nil, fmt.Errorf("modbus tcp: unexpected read response len=%d for qty=%d", len(resp), qty)
	}
	return bytesToRegs(resp[2:]), nil
}

func (c *TCPClient) WriteSingleRegister(ctx context.Context, slaveID uint8, addr, val uint16) error {
	pdu := make([]byte, 5)
	pdu[0] = fcWriteSingleRegister
	binary.BigEndian.PutUint16(pdu[1:3], addr)
	binary.BigEndian.PutUint16(pdu[3:5], val)

	resp, err := c.transact(ctx, slaveID, pdu)
	if err != nil {
		return err
	}
	if len(resp) != 5 || binary.BigEndian.Uint16(resp[1:3]) != addr || binary.BigEndian.Uint16(resp[3:5]) != val {
		return errors.New("modbus tcp: write single echo mismatch")
	}
	return nil
}

func (c *TCPClient) WriteMultipleRegisters(ctx context.Context, slaveID uint8, addr uint16, vals []uint16) error {
	if len(vals) == 0 || len(vals) > 123 {
		return fmt.Errorf("invalid write register count %d", len(vals))
	}
	pdu := make([]byte, 6+len(vals)*2)
	pdu[0] = fcWriteMultipleRegisters
	binary.BigEndian.PutUint16(pdu[1:3], addr)
	binary.BigEndian.PutUint16(pdu[3:5], uint16(len(vals)))
	pdu[5] = uint8(len(vals) * 2)
	for i, v := range vals {
		binary.BigEndian.PutUint16(pdu[6+i*2:8+i*2], v)
	}

	resp, err := c.transact(ctx, slaveID, pdu)
	if err != nil {
		return err
	}
	if len(resp) != 5 || binary.BigEndian.Uint16(resp[1:3]) != addr || binary.BigEndian.Uint16(resp[3:5]) != uint16(len(vals)) {
		return errors.New("modbus tcp: write multiple echo mismatch")
	}
	return nil
}

func (c *TCPClient) ensureConn(ctx context.Context) (net.Conn, error) {
	if c.conn != nil {
		return c.conn, nil
	}
	var d net.Dialer
	d.Timeout = c.timeout
	conn, err := d.DialContext(ctx, "tcp", c.addr)
	if err != nil {
		return nil, fmt.Errorf("modbus tcp dial %s: %w", c.addr, err)
	}
	c.conn = conn
	return conn, nil
}

func (c *TCPClient) dropConn() {
	if c.conn != nil {
		_ = c.conn.Close()
		c.conn = nil
	}
}

func (c *TCPClient) transact(ctx context.Context, slaveID uint8, pdu []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	conn, err := c.ensureConn(ctx)
	if err != nil {
		return nil, err
	}

	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	tx := uint16(c.txID.Add(1))
	req := make([]byte, 7+len(pdu))
	binary.BigEndian.PutUint16(req[0:2], tx)
	binary.BigEndian.PutUint16(req[2:4], 0) // Modbus protocol ID
	binary.BigEndian.PutUint16(req[4:6], uint16(1+len(pdu)))
	req[6] = slaveID
	copy(req[7:], pdu)

	if _, err := conn.Write(req); err != nil {
		c.dropConn()
		return nil, fmt.Errorf("modbus tcp write: %w", err)
	}

	mbap := make([]byte, 7)
	if _, err := io.ReadFull(conn, mbap); err != nil {
		c.dropConn()
		return nil, fmt.Errorf("modbus tcp read header: %w", err)
	}
	respTx := binary.BigEndian.Uint16(mbap[0:2])
	respLen := int(binary.BigEndian.Uint16(mbap[4:6]))
	if respTx != tx {
		c.dropConn()
		return nil, fmt.Errorf("modbus tcp: tx id mismatch (want %d, got %d)", tx, respTx)
	}
	if respLen < 2 || respLen > 260 {
		c.dropConn()
		return nil, fmt.Errorf("modbus tcp: invalid length %d", respLen)
	}

	respPDU := make([]byte, respLen-1)
	if _, err := io.ReadFull(conn, respPDU); err != nil {
		c.dropConn()
		return nil, fmt.Errorf("modbus tcp read pdu: %w", err)
	}

	fc := pdu[0]
	if respPDU[0] == fc|0x80 && len(respPDU) >= 2 {
		return nil, &ExceptionError{FunctionCode: fc, Code: respPDU[1]}
	}
	if respPDU[0] != fc {
		return nil, fmt.Errorf("modbus tcp: function mismatch (want 0x%02X, got 0x%02X)", fc, respPDU[0])
	}
	return respPDU, nil
}

func bytesToRegs(b []byte) []uint16 {
	n := len(b) / 2
	out := make([]uint16, n)
	for i := range n {
		out[i] = binary.BigEndian.Uint16(b[i*2 : i*2+2])
	}
	return out
}

// Compile-time check that go.bug.st/serial.Port satisfies rtuConn.
var _ rtuConn = (gserial.Port)(nil)

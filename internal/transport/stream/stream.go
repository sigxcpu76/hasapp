package stream

import (
	"fmt"
	"net"
	"time"

	gserial "go.bug.st/serial"

	"github.com/sigxcpu/hasapp/internal/model"
)

// Port is a reconnectable byte-stream transport (RS232/RS485 serial or serial-over-TCP).
type Port interface {
	Open() error
	Close() error
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	SetReadTimeout(d time.Duration) error
	SetWriteTimeout(d time.Duration) error
	FlushInput() error
}

// NewPort creates a Serial or Serial-over-TCP Port from ConnectionConfig.
func NewPort(cfg model.ConnectionConfig, defaultBaud int) (Port, error) {
	switch cfg.Type {
	case model.ConnSerial:
		return NewSerialPort(cfg.Address, cfg.EffectiveBaud(defaultBaud)), nil
	case model.ConnTCP:
		return NewTCPPort(cfg.Address, cfg.Timeout()), nil
	default:
		return nil, fmt.Errorf("stream transport does not support connection type %q", cfg.Type)
	}
}

// SerialPort wraps go.bug.st/serial with lazy reopen support.
type SerialPort struct {
	path string
	baud int
	port gserial.Port
}

func NewSerialPort(path string, baud int) *SerialPort {
	return &SerialPort{path: path, baud: baud}
}

func (s *SerialPort) Open() error {
	if s.port != nil {
		return nil
	}
	p, err := gserial.Open(s.path, &gserial.Mode{
		BaudRate: s.baud,
		DataBits: 8,
		Parity:   gserial.NoParity,
		StopBits: gserial.OneStopBit,
	})
	if err != nil {
		return fmt.Errorf("open serial %s (%d): %w", s.path, s.baud, err)
	}
	s.port = p
	return nil
}

func (s *SerialPort) Close() error {
	if s.port == nil {
		return nil
	}
	err := s.port.Close()
	s.port = nil
	return err
}

func (s *SerialPort) Read(p []byte) (int, error) {
	if s.port == nil {
		return 0, fmt.Errorf("serial port %s not open", s.path)
	}
	return s.port.Read(p)
}

func (s *SerialPort) Write(p []byte) (int, error) {
	if s.port == nil {
		return 0, fmt.Errorf("serial port %s not open", s.path)
	}
	return s.port.Write(p)
}

func (s *SerialPort) SetReadTimeout(d time.Duration) error {
	if s.port == nil {
		return nil
	}
	return s.port.SetReadTimeout(d)
}

func (s *SerialPort) SetWriteTimeout(_ time.Duration) error {
	return nil
}

func (s *SerialPort) FlushInput() error {
	if s.port == nil {
		return nil
	}
	return s.port.ResetInputBuffer()
}

// TCPPort wraps a raw TCP serial-bridge connection (e.g. USR-TCP232, EW11, ser2net).
type TCPPort struct {
	addr        string
	dialTimeout time.Duration
	conn        net.Conn
}

func NewTCPPort(addr string, dialTimeout time.Duration) *TCPPort {
	if dialTimeout <= 0 {
		dialTimeout = 3 * time.Second
	}
	return &TCPPort{addr: addr, dialTimeout: dialTimeout}
}

func (t *TCPPort) Open() error {
	if t.conn != nil {
		return nil
	}
	c, err := net.DialTimeout("tcp", t.addr, t.dialTimeout)
	if err != nil {
		return fmt.Errorf("dial tcp %s: %w", t.addr, err)
	}
	t.conn = c
	return nil
}

func (t *TCPPort) Close() error {
	if t.conn == nil {
		return nil
	}
	err := t.conn.Close()
	t.conn = nil
	return err
}

func (t *TCPPort) Read(p []byte) (int, error) {
	if t.conn == nil {
		return 0, fmt.Errorf("tcp port %s not open", t.addr)
	}
	return t.conn.Read(p)
}

func (t *TCPPort) Write(p []byte) (int, error) {
	if t.conn == nil {
		return 0, fmt.Errorf("tcp port %s not open", t.addr)
	}
	return t.conn.Write(p)
}

func (t *TCPPort) SetReadTimeout(d time.Duration) error {
	if t.conn == nil {
		return nil
	}
	return t.conn.SetReadDeadline(time.Now().Add(d))
}

func (t *TCPPort) SetWriteTimeout(d time.Duration) error {
	if t.conn == nil {
		return nil
	}
	return t.conn.SetWriteDeadline(time.Now().Add(d))
}

func (t *TCPPort) FlushInput() error {
	if t.conn == nil {
		return nil
	}
	_ = t.conn.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
	buf := make([]byte, 512)
	for {
		n, err := t.conn.Read(buf)
		if n == 0 || err != nil {
			break
		}
	}
	_ = t.conn.SetReadDeadline(time.Time{})
	return nil
}

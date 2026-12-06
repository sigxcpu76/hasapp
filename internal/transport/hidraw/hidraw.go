package hidraw

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

// Conn provides chunked 8-byte USB-HID request/response I/O for Linux /dev/hidraw* devices
// (commonly used by Voltronic / Axpert / MPP Solar USB-B ports).
type Conn struct {
	busMu   *sync.Mutex
	path    string
	timeout time.Duration
	file    *os.File
	closed  bool
}

// Open opens a /dev/hidraw* device for read/write access.
func Open(path string, timeout time.Duration) (*Conn, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open hidraw %s: %w", path, err)
	}
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	return &Conn{
		busMu:   serial.DefaultBusLocker.Lock(path),
		path:    path,
		timeout: timeout,
		file:    f,
	}, nil
}

// Close closes the underlying hidraw file descriptor.
func (c *Conn) Close() error {
	c.busMu.Lock()
	defer c.busMu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.file.Close()
}

// Transact writes a frame in 8-byte zero-padded HID reports and reads until '\r' or timeout.
func (c *Conn) Transact(ctx context.Context, frame []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.busMu.Lock()
	defer c.busMu.Unlock()

	if c.closed {
		return nil, errors.New("hidraw: connection closed")
	}

	// Voltronic USB-HID interfaces expect 8-byte chunks padded with NUL bytes.
	for off := 0; off < len(frame); off += 8 {
		var chunk [8]byte
		copy(chunk[:], frame[off:])
		if _, err := c.file.Write(chunk[:]); err != nil {
			return nil, fmt.Errorf("hidraw write %s: %w", c.path, err)
		}
	}

	deadline := time.Now().Add(c.timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}

	var out bytes.Buffer
	buf := make([]byte, 8)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_ = c.file.SetReadDeadline(deadline)
		n, err := c.file.Read(buf)
		if n > 0 {
			for _, b := range buf[:n] {
				if b == 0x00 {
					continue
				}
				out.WriteByte(b)
				if b == '\r' {
					return out.Bytes(), nil
				}
			}
		}
		if err != nil {
			return nil, fmt.Errorf("hidraw read %s: %w", c.path, err)
		}
		if out.Len() > 1024 {
			return nil, errors.New("hidraw: response exceeded 1024 bytes without CR")
		}
	}
}

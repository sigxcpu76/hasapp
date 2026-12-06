package modbus

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/sigxcpu/hasapp/internal/model"
)

func TestCRC16(t *testing.T) {
	// Standard Modbus RTU frame: slave 1, FC 0x03, addr 0x0000, qty 0x0002 -> CRC 0x0BC4 (wire: C4 0B)
	frame := []byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x02}
	got := CRC16(frame)
	if got != 0x0BC4 {
		t.Fatalf("CRC16 = 0x%04X, want 0x0BC4", got)
	}
}

type fakeRTUConn struct {
	tx      bytes.Buffer
	rx      *bytes.Reader
	handler func(req []byte) []byte
}

func (f *fakeRTUConn) Write(p []byte) (int, error) {
	f.tx.Reset()
	f.tx.Write(p)
	if f.handler != nil {
		f.rx = bytes.NewReader(f.handler(p))
	}
	return len(p), nil
}

func (f *fakeRTUConn) Read(p []byte) (int, error) {
	if f.rx == nil {
		return 0, io.EOF
	}
	return f.rx.Read(p)
}

func (f *fakeRTUConn) Close() error            { return nil }
func (f *fakeRTUConn) ResetInputBuffer() error { return nil }

func TestRTUClientReadAndException(t *testing.T) {
	fc := &fakeRTUConn{
		handler: func(req []byte) []byte {
			if err := verifyRTUCRC(req); err != nil {
				t.Errorf("request CRC invalid: %v", err)
			}
			// Return 2 registers: 0x01F4 (500), 0xFF9C (-100)
			resp := []byte{0x01, 0x03, 0x04, 0x01, 0xF4, 0xFF, 0x9C}
			crc := CRC16(resp)
			resp = append(resp, byte(crc), byte(crc>>8))
			return resp
		},
	}
	client := &RTUClient{
		busMu:   &sync.Mutex{},
		conn:    fc,
		timeout: time.Second,
	}

	regs, err := client.ReadHoldingRegisters(context.Background(), 1, 100, 2)
	if err != nil {
		t.Fatalf("ReadHoldingRegisters: %v", err)
	}
	if len(regs) != 2 || regs[0] != 500 || regs[1] != 0xFF9C {
		t.Fatalf("unexpected regs: %v", regs)
	}

	// Test Modbus exception response (illegal data address = 0x02).
	fc.handler = func(req []byte) []byte {
		resp := []byte{0x01, 0x83, 0x02}
		crc := CRC16(resp)
		return append(resp, byte(crc), byte(crc>>8))
	}
	_, err = client.ReadHoldingRegisters(context.Background(), 1, 9999, 1)
	var exc *ExceptionError
	if !errors.As(err, &exc) || exc.Code != 0x02 {
		t.Fatalf("expected ExceptionError code 0x02, got %v", err)
	}
}

func TestTCPClientReadAndWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		for {
			mbap := make([]byte, 7)
			if _, err := io.ReadFull(conn, mbap); err != nil {
				return
			}
			length := int(binary.BigEndian.Uint16(mbap[4:6]))
			pdu := make([]byte, length-1)
			if _, err := io.ReadFull(conn, pdu); err != nil {
				return
			}
			var respPDU []byte
			switch pdu[0] {
			case fcReadHoldingRegisters:
				respPDU = []byte{fcReadHoldingRegisters, 0x02, 0x02, 0x1A} // 538
			case fcWriteSingleRegister:
				respPDU = pdu // echo
			}
			out := make([]byte, 7+len(respPDU))
			copy(out[0:4], mbap[0:4])
			binary.BigEndian.PutUint16(out[4:6], uint16(1+len(respPDU)))
			out[6] = mbap[6]
			copy(out[7:], respPDU)
			_, _ = conn.Write(out)
		}
	}()

	client := NewTCPClient(model.ConnectionConfig{
		Type:      model.ConnTCP,
		Address:   ln.Addr().String(),
		TimeoutMs: 1000,
	})
	defer client.Close()

	regs, err := client.ReadHoldingRegisters(context.Background(), 1, 184, 1)
	if err != nil {
		t.Fatalf("ReadHoldingRegisters: %v", err)
	}
	if len(regs) != 1 || regs[0] != 538 {
		t.Fatalf("got %v, want [538]", regs)
	}

	if err := client.WriteSingleRegister(context.Background(), 1, 210, 80); err != nil {
		t.Fatalf("WriteSingleRegister: %v", err)
	}
}

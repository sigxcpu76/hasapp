package jkbms

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	gserial "go.bug.st/serial"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

func init() {
	driver.Register(meta, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return &Driver{cfg: cfg}, nil
	})
}

var meta = driver.Metadata{
	ID:           "jkbms_rs485",
	Name:         "JK BMS (RS485 / GPS-UART)",
	Manufacturer: "Jikong (JK BMS)",
	Category:     model.CategoryBattery,
	Description:  "JK BMS (B1A/B2A/PB series) over RS485 or TTL-UART GPS port using the 4E57 binary protocol (115200 baud).",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
	},
	DefaultBaud: 115200,
}

// Driver communicates with JK BMS units over serial/RS485.
type Driver struct {
	cfg   model.DeviceConfig
	busMu *sync.Mutex
	port  gserial.Port
}

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	return []model.Entity{
		{ID: "battery_voltage", Name: "Pack Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(2)},
		{ID: "battery_current", Name: "Pack Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)},
		{ID: "battery_power", Name: "Pack Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)},
		{ID: "battery_soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)},
		{ID: "total_capacity", Name: "Nominal Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cycle_count", Name: "Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_count", Name: "Cell Count", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_voltage_min", Name: "Min Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_max", Name: "Max Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_delta", Name: "Cell Voltage Delta", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "mV", Precision: model.IntPtr(0)},
		{ID: "mosfet_temperature", Name: "MOSFET Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "battery_temperature_1", Name: "Battery Temperature 1", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(0)},
		{ID: "battery_temperature_2", Name: "Battery Temperature 2", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(0)},

		// Writable MOS / balancer switches & protection voltages
		{ID: "charge_mos_enabled", Name: "Charge MOSFET", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Protection & MOSFETs", Description: "Enable or cut off battery charging path (reg 0xAB).", RequiresConfirm: true},
		{ID: "discharge_mos_enabled", Name: "Discharge MOSFET", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Protection & MOSFETs", Description: "Enable or cut off battery discharging path (reg 0xAC).", RequiresConfirm: true},
		{ID: "balancer_enabled", Name: "Active Balancer", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Protection & MOSFETs", Description: "Enable active cell-to-cell voltage balancing (reg 0xAD)."},
		{ID: "cell_ovp_voltage", Name: "Cell Over-Voltage Protection", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Protection & Balancing", Description: "Single cell OVP cutoff threshold (reg 0x90).", Min: 3.30, Max: 4.30, Step: 0.01, Precision: model.IntPtr(3)},
		{ID: "cell_uvp_voltage", Name: "Cell Under-Voltage Protection", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Protection & Balancing", Description: "Single cell UVP cutoff threshold (reg 0x92).", Min: 2.20, Max: 3.30, Step: 0.01, Precision: model.IntPtr(3)},
		{ID: "balance_start_voltage", Name: "Balance Start Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Protection & Balancing", Description: "Minimum cell voltage to start active balancing (reg 0xA3).", Min: 3.00, Max: 4.20, Step: 0.01, Precision: model.IntPtr(3)},
	}
}

func (d *Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.port == nil {
		p, err := serial.Open(d.cfg.Connection, meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.port = p
		d.busMu = serial.DefaultBusLocker.Lock(d.cfg.Connection.Address)
	}
	raw, err := d.exchange(ctx, buildReadAllFrame())
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("jkbms probe: %w", err)
	}
	_, fw, err := parseResponse(raw)
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, err
	}
	return model.DeviceInfo{
		Manufacturer:    meta.Manufacturer,
		Model:           meta.Name,
		FirmwareVersion: fw,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.port == nil {
		return model.Reading{}, errors.New("jkbms: not connected")
	}
	raw, err := d.exchange(ctx, buildReadAllFrame())
	if err != nil {
		return model.Reading{}, err
	}
	vals, _, err := parseResponse(raw)
	if err != nil {
		return model.Reading{}, err
	}
	return model.Reading{Timestamp: time.Now().UTC(), Values: vals}, nil
}

func (d *Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.port == nil {
		return errors.New("jkbms: not connected")
	}
	switch entityID {
	case "charge_mos_enabled", "discharge_mos_enabled", "balancer_enabled":
		var reg byte
		switch entityID {
		case "charge_mos_enabled":
			reg = 0xAB
		case "discharge_mos_enabled":
			reg = 0xAC
		case "balancer_enabled":
			reg = 0xAD
		}
		var bval byte
		if parseBoolish(value) {
			bval = 1
		}
		_, err := d.exchange(ctx, buildWriteFrame(reg, bval))
		return err
	case "cell_ovp_voltage", "cell_uvp_voltage", "balance_start_voltage":
		v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(value)), 64)
		if err != nil {
			return fmt.Errorf("jkbms: invalid voltage %v", value)
		}
		mv := uint16(math.Round(v * 1000))
		var reg byte
		switch entityID {
		case "cell_ovp_voltage":
			reg = 0x90
		case "cell_uvp_voltage":
			reg = 0x92
		case "balance_start_voltage":
			reg = 0xA3
		}
		_, err = d.exchange(ctx, buildWriteUint16Frame(reg, mv))
		return err
	default:
		return fmt.Errorf("jkbms: entity %q is not writable", entityID)
	}
}

func (d *Driver) Close() error {
	if d.port != nil {
		err := d.port.Close()
		d.port = nil
		return err
	}
	return nil
}

func (d *Driver) exchange(ctx context.Context, req []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.busMu.Lock()
	defer d.busMu.Unlock()

	_ = d.port.ResetInputBuffer()
	if _, err := d.port.Write(req); err != nil {
		return nil, fmt.Errorf("jkbms write: %w", err)
	}

	// Read 4-byte header: 0x4E 0x57 <lenHi> <lenLo>
	hdr := make([]byte, 4)
	if err := readFull(ctx, d.port, hdr, d.cfg.Connection.Timeout()); err != nil {
		return nil, fmt.Errorf("jkbms read header: %w", err)
	}
	if hdr[0] != 0x4E || hdr[1] != 0x57 {
		return nil, fmt.Errorf("jkbms: invalid STX %02X %02X", hdr[0], hdr[1])
	}
	frameLen := int(binary.BigEndian.Uint16(hdr[2:4]))
	if frameLen < 12 || frameLen > 1024 {
		return nil, fmt.Errorf("jkbms: invalid frame length %d", frameLen)
	}

	// Total frame bytes = 2 (STX) + frameLen. We already read 4 bytes.
	rem := make([]byte, frameLen-2)
	if err := readFull(ctx, d.port, rem, d.cfg.Connection.Timeout()); err != nil {
		return nil, fmt.Errorf("jkbms read body: %w", err)
	}
	full := make([]byte, 0, 4+len(rem))
	full = append(full, hdr...)
	full = append(full, rem...)
	return full, nil
}

func readFull(ctx context.Context, r io.Reader, buf []byte, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	off := 0
	for off < len(buf) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timeout after %d/%d bytes", off, len(buf))
		}
		n, err := r.Read(buf[off:])
		off += n
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("timeout after %d/%d bytes", off, len(buf))
		}
	}
	return nil
}

func buildReadAllFrame() []byte {
	// 4E 57 00 13 00 00 00 00 06 03 00 00 00 00 00 00 68 <chk32>
	frame := []byte{
		0x4E, 0x57, 0x00, 0x13,
		0x00, 0x00, 0x00, 0x00,
		0x06, 0x03, 0x00, 0x00,
		0x00, 0x00, 0x00, 0x00,
		0x68,
	}
	return appendChecksum(frame)
}

func buildWriteFrame(reg, val byte) []byte {
	// 4E 57 00 14 00 00 00 00 02 03 00 <reg> <val> 00 00 00 00 68 <chk32>
	frame := []byte{
		0x4E, 0x57, 0x00, 0x14,
		0x00, 0x00, 0x00, 0x00,
		0x02, 0x03, 0x00, reg, val,
		0x00, 0x00, 0x00, 0x00,
		0x68,
	}
	return appendChecksum(frame)
}

func buildWriteUint16Frame(reg byte, val uint16) []byte {
	// 4E 57 00 15 00 00 00 00 02 03 00 <reg> <valHi> <valLo> 00 00 00 00 68 <chk32>
	frame := []byte{
		0x4E, 0x57, 0x00, 0x15,
		0x00, 0x00, 0x00, 0x00,
		0x02, 0x03, 0x00, reg, byte(val >> 8), byte(val),
		0x00, 0x00, 0x00, 0x00,
		0x68,
	}
	return appendChecksum(frame)
}

func appendChecksum(frame []byte) []byte {
	var sum uint32
	for _, b := range frame {
		sum += uint32(b)
	}
	return binary.BigEndian.AppendUint32(frame, sum)
}

// Known JK BMS TLV record lengths for skipping unhandled tags accurately.
var jkTagLen = map[byte]int{
	0x80: 2, 0x81: 2, 0x82: 2, 0x83: 2, 0x84: 2,
	0x85: 1, 0x86: 1, 0x87: 2, 0x89: 4, 0x8A: 2,
	0x8B: 2, 0x8C: 2, 0x8E: 2, 0x8F: 2, 0x90: 2,
	0x91: 2, 0x92: 2, 0x93: 2, 0x94: 2, 0x95: 2,
	0x96: 2, 0x97: 2, 0x98: 2, 0x99: 2, 0x9A: 2,
	0x9B: 2, 0x9C: 2, 0x9D: 1, 0x9E: 2, 0x9F: 2,
	0xA0: 2, 0xA1: 2, 0xA2: 2, 0xA3: 2, 0xA4: 2,
	0xA5: 2, 0xA6: 2, 0xA7: 2, 0xA8: 2, 0xA9: 1,
	0xAA: 4, 0xAB: 1, 0xAC: 1, 0xAD: 1, 0xAE: 1,
	0xAF: 1, 0xB0: 2, 0xB1: 1, 0xB2: 10, 0xB3: 1,
	0xB4: 8, 0xB5: 4, 0xB6: 4, 0xB7: 15, 0xB8: 1,
	0xB9: 4, 0xBA: 24, 0xC0: 1,
}

func parseResponse(raw []byte) (map[string]any, string, error) {
	if len(raw) < 20 || raw[0] != 0x4E || raw[1] != 0x57 {
		return nil, "", errors.New("jkbms: malformed response")
	}
	var wantSum uint32
	for _, b := range raw[:len(raw)-4] {
		wantSum += uint32(b)
	}
	gotSum := binary.BigEndian.Uint32(raw[len(raw)-4:])
	if wantSum != gotSum {
		return nil, "", fmt.Errorf("jkbms: checksum mismatch (want 0x%08X, got 0x%08X)", wantSum, gotSum)
	}
	if raw[len(raw)-5] != 0x68 {
		return nil, "", fmt.Errorf("jkbms: missing 0x68 end marker (got 0x%02X)", raw[len(raw)-5])
	}

	vals := make(map[string]any)
	var fw string

	// TLV data starts at offset 11 and ends before 4B record number + 0x68 + 4B checksum (9 bytes).
	end := len(raw) - 9
	pos := 11
	var packV, packA float64
	var hasV, hasA bool

	for pos < end {
		tag := raw[pos]
		pos++
		if tag == 0x79 {
			if pos >= end {
				break
			}
			bLen := int(raw[pos])
			pos++
			if pos+bLen > end {
				break
			}
			var minMV, maxMV uint16 = 0xFFFF, 0
			cellCount := bLen / 3
			for i := 0; i+3 <= bLen; i += 3 {
				mv := binary.BigEndian.Uint16(raw[pos+i+1 : pos+i+3])
				if mv < minMV {
					minMV = mv
				}
				if mv > maxMV {
					maxMV = mv
				}
			}
			vals["cell_count"] = cellCount
			if cellCount > 0 {
				vals["cell_voltage_min"] = roundTo(float64(minMV)*0.001, 3)
				vals["cell_voltage_max"] = roundTo(float64(maxMV)*0.001, 3)
				vals["cell_voltage_delta"] = int(maxMV - minMV)
			}
			pos += bLen
			continue
		}

		tLen, known := jkTagLen[tag]
		if !known || pos+tLen > end {
			break
		}
		d := raw[pos : pos+tLen]
		pos += tLen

		switch tag {
		case 0x80:
			vals["mosfet_temperature"] = decodeJKTemp(binary.BigEndian.Uint16(d))
		case 0x81:
			vals["battery_temperature_1"] = decodeJKTemp(binary.BigEndian.Uint16(d))
		case 0x82:
			vals["battery_temperature_2"] = decodeJKTemp(binary.BigEndian.Uint16(d))
		case 0x83:
			packV = roundTo(float64(binary.BigEndian.Uint16(d))*0.01, 2)
			vals["battery_voltage"] = packV
			hasV = true
		case 0x84:
			rawI := binary.BigEndian.Uint16(d)
			mag := float64(rawI&0x7FFF) * 0.01
			if rawI&0x8000 != 0 {
				packA = roundTo(mag, 2) // charging
			} else {
				packA = roundTo(-mag, 2) // discharging
			}
			vals["battery_current"] = packA
			hasA = true
		case 0x85:
			vals["battery_soc"] = int(d[0])
		case 0x87:
			vals["cycle_count"] = int(binary.BigEndian.Uint16(d))
		case 0x90:
			vals["cell_ovp_voltage"] = roundTo(float64(binary.BigEndian.Uint16(d))*0.001, 3)
		case 0x92:
			vals["cell_uvp_voltage"] = roundTo(float64(binary.BigEndian.Uint16(d))*0.001, 3)
		case 0xA3:
			vals["balance_start_voltage"] = roundTo(float64(binary.BigEndian.Uint16(d))*0.001, 3)
		case 0xAA:
			vals["total_capacity"] = int(binary.BigEndian.Uint32(d))
		case 0xAB:
			vals["charge_mos_enabled"] = d[0] != 0
		case 0xAC:
			vals["discharge_mos_enabled"] = d[0] != 0
		case 0xAD:
			vals["balancer_enabled"] = d[0] != 0
		case 0xB7:
			fw = strings.TrimSpace(strings.TrimRight(string(d), "\x00"))
		}
	}

	if hasV && hasA {
		vals["battery_power"] = roundTo(packV*packA, 1)
	}
	return vals, fw, nil
}

func decodeJKTemp(raw uint16) int {
	if raw > 100 {
		return -int(raw - 100)
	}
	return int(raw)
}

func parseBoolish(v any) bool {
	switch b := v.(type) {
	case bool:
		return b
	default:
		s := strings.ToUpper(strings.TrimSpace(fmt.Sprint(v)))
		return s == "ON" || s == "TRUE" || s == "1"
	}
}

func roundTo(v float64, prec int) float64 {
	pow := math.Pow(10, float64(prec))
	return math.Round(v*pow) / pow
}

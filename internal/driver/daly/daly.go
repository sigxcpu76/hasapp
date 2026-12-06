package daly

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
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
		return &Driver{
			cfg:      cfg,
			hostAddr: cfg.Connection.EffectiveSlaveID(meta.DefaultSlaveID),
		}, nil
	})
}

var meta = driver.Metadata{
	ID:           "daly_uart",
	Name:         "Daly Smart BMS (UART / RS485)",
	Manufacturer: "Daly",
	Category:     model.CategoryBattery,
	Description:  "Daly Smart BMS over UART or RS485 using the 13-byte 0xA5 binary protocol (9600 baud, host address 0x40=64).",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
	},
	DefaultBaud:    9600,
	DefaultSlaveID: 0x40, // 64 = PC/RS485 host address
}

// Driver communicates with Daly Smart BMS units over serial.
type Driver struct {
	cfg      model.DeviceConfig
	hostAddr uint8
	busMu    *sync.Mutex
	port     gserial.Port
}

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	return []model.Entity{
		{ID: "battery_voltage", Name: "Pack Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "battery_current", Name: "Pack Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)},
		{ID: "battery_power", Name: "Pack Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)},
		{ID: "battery_soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(1)},
		{ID: "battery_state", Name: "Battery State", Component: model.ComponentSensor, Icon: "mdi:battery-charging"},
		{ID: "remaining_capacity", Name: "Remaining Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", Precision: model.IntPtr(2)},
		{ID: "cycle_count", Name: "Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_count", Name: "Cell Count", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_voltage_min", Name: "Min Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_max", Name: "Max Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_delta", Name: "Cell Voltage Delta", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "mV", Precision: model.IntPtr(0)},
		{ID: "temperature_max", Name: "Max Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(0)},
		{ID: "temperature_min", Name: "Min Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(0)},

		// Writable MOS controls (0xD9 discharge, 0xDA charge)
		{ID: "charge_mos_enabled", Name: "Charge MOSFET", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Protection & MOSFETs", Description: "Enable or cut off battery charging path.", RequiresConfirm: true},
		{ID: "discharge_mos_enabled", Name: "Discharge MOSFET", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Protection & MOSFETs", Description: "Enable or cut off battery discharging path.", RequiresConfirm: true},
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
	// Probe with 0x90 (SOC/voltage/current).
	if _, err := d.query(ctx, 0x90, [8]byte{}); err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("daly probe 0x90: %w", err)
	}
	return model.DeviceInfo{
		Manufacturer: meta.Manufacturer,
		Model:        meta.Name,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.port == nil {
		return model.Reading{}, errors.New("daly: not connected")
	}
	vals := make(map[string]any)

	r90, err := d.query(ctx, 0x90, [8]byte{})
	if err != nil {
		return model.Reading{}, fmt.Errorf("daly 0x90: %w", err)
	}
	parse0x90(r90, vals)

	if r91, err := d.query(ctx, 0x91, [8]byte{}); err == nil {
		parse0x91(r91, vals)
	}
	if r92, err := d.query(ctx, 0x92, [8]byte{}); err == nil {
		parse0x92(r92, vals)
	}
	if r93, err := d.query(ctx, 0x93, [8]byte{}); err == nil {
		parse0x93(r93, vals)
	}
	if r94, err := d.query(ctx, 0x94, [8]byte{}); err == nil {
		parse0x94(r94, vals)
	}

	return model.Reading{Timestamp: time.Now().UTC(), Values: vals}, nil
}

func (d *Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.port == nil {
		return errors.New("daly: not connected")
	}
	var cmd byte
	switch entityID {
	case "discharge_mos_enabled":
		cmd = 0xD9
	case "charge_mos_enabled":
		cmd = 0xDA
	default:
		return fmt.Errorf("daly: entity %q is not writable", entityID)
	}
	var data [8]byte
	if parseBoolish(value) {
		data[0] = 1
	}
	_, err := d.query(ctx, cmd, data)
	return err
}

func (d *Driver) Close() error {
	if d.port != nil {
		err := d.port.Close()
		d.port = nil
		return err
	}
	return nil
}

func (d *Driver) query(ctx context.Context, cmd byte, data [8]byte) ([8]byte, error) {
	var out [8]byte
	if err := ctx.Err(); err != nil {
		return out, err
	}
	d.busMu.Lock()
	defer d.busMu.Unlock()

	_ = d.port.ResetInputBuffer()
	req := buildFrame(d.hostAddr, cmd, data)
	if _, err := d.port.Write(req[:]); err != nil {
		return out, fmt.Errorf("daly write: %w", err)
	}

	resp := make([]byte, 13)
	if err := readFull(ctx, d.port, resp, d.cfg.Connection.Timeout()); err != nil {
		return out, fmt.Errorf("daly read: %w", err)
	}
	if err := verifyFrame(resp, cmd); err != nil {
		return out, err
	}
	copy(out[:], resp[4:12])
	return out, nil
}

func buildFrame(hostAddr, cmd byte, data [8]byte) [13]byte {
	var f [13]byte
	f[0] = 0xA5
	f[1] = hostAddr
	f[2] = cmd
	f[3] = 0x08
	copy(f[4:12], data[:])
	var sum byte
	for i := range 12 {
		sum += f[i]
	}
	f[12] = sum
	return f
}

func verifyFrame(f []byte, expectedCmd byte) error {
	if len(f) != 13 {
		return fmt.Errorf("daly: invalid length %d", len(f))
	}
	if f[0] != 0xA5 {
		return fmt.Errorf("daly: invalid start byte 0x%02X", f[0])
	}
	if f[2] != expectedCmd {
		return fmt.Errorf("daly: command mismatch (want 0x%02X, got 0x%02X)", expectedCmd, f[2])
	}
	var sum byte
	for i := range 12 {
		sum += f[i]
	}
	if sum != f[12] {
		return fmt.Errorf("daly: checksum mismatch (want 0x%02X, got 0x%02X)", sum, f[12])
	}
	return nil
}

func parse0x90(d [8]byte, vals map[string]any) {
	v := roundTo(float64(binary.BigEndian.Uint16(d[0:2]))*0.1, 1)
	i := roundTo(float64(int(binary.BigEndian.Uint16(d[4:6]))-30000)*0.1, 1)
	soc := roundTo(float64(binary.BigEndian.Uint16(d[6:8]))*0.1, 1)
	vals["battery_voltage"] = v
	vals["battery_current"] = i
	vals["battery_power"] = roundTo(v*i, 1)
	vals["battery_soc"] = soc
}

func parse0x91(d [8]byte, vals map[string]any) {
	maxMV := binary.BigEndian.Uint16(d[0:2])
	minMV := binary.BigEndian.Uint16(d[3:5])
	vals["cell_voltage_max"] = roundTo(float64(maxMV)*0.001, 3)
	vals["cell_voltage_min"] = roundTo(float64(minMV)*0.001, 3)
	if maxMV >= minMV {
		vals["cell_voltage_delta"] = int(maxMV - minMV)
	}
}

func parse0x92(d [8]byte, vals map[string]any) {
	vals["temperature_max"] = int(d[0]) - 40
	vals["temperature_min"] = int(d[2]) - 40
}

func parse0x93(d [8]byte, vals map[string]any) {
	stateMap := map[byte]string{0: "Stationary", 1: "Charging", 2: "Discharging"}
	if s, ok := stateMap[d[0]]; ok {
		vals["battery_state"] = s
	} else {
		vals["battery_state"] = fmt.Sprintf("unknown_%d", d[0])
	}
	vals["charge_mos_enabled"] = d[1] != 0
	vals["discharge_mos_enabled"] = d[2] != 0
	remMAh := binary.BigEndian.Uint32(d[4:8])
	vals["remaining_capacity"] = roundTo(float64(remMAh)*0.001, 2)
}

func parse0x94(d [8]byte, vals map[string]any) {
	vals["cell_count"] = int(d[0])
	vals["cycle_count"] = int(binary.BigEndian.Uint16(d[5:7]))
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

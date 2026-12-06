package seplos

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/ydt1363"
)

func init() {
	driver.Register(meta, func(cfg model.DeviceConfig) (driver.Driver, error) {
		// Seplos pack addresses start at 0x00 (SlaveID 0 -> 0x00, or explicit SlaveID).
		return &Driver{
			cfg:  cfg,
			addr: cfg.Connection.SlaveID,
		}, nil
	})
}

var meta = driver.Metadata{
	ID:           "seplos_rs485",
	Name:         "Seplos BMS v2 (RS485)",
	Manufacturer: "Seplos",
	Category:     model.CategoryBattery,
	Description:  "Seplos 10C/10E/Mason BMS packs over RS485 (YD/T 1363.3 protocol, 19200 baud, pack address 0+).",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
	},
	DefaultBaud:    19200,
	DefaultSlaveID: 0,
}

// Driver communicates with Seplos v2 BMS packs over RS485.
type Driver struct {
	cfg    model.DeviceConfig
	addr   uint8
	client *ydt1363.Client
}

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	return []model.Entity{
		{ID: "battery_voltage", Name: "Pack Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(2)},
		{ID: "port_voltage", Name: "Port Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", EntityCategory: "diagnostic", Precision: model.IntPtr(2)},
		{ID: "battery_current", Name: "Pack Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)},
		{ID: "battery_power", Name: "Pack Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)},
		{ID: "battery_soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(1)},
		{ID: "battery_soh", Name: "State of Health", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", EntityCategory: "diagnostic", Precision: model.IntPtr(1)},
		{ID: "remaining_capacity", Name: "Remaining Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", Precision: model.IntPtr(2)},
		{ID: "total_capacity", Name: "Total Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: model.IntPtr(2)},
		{ID: "cycle_count", Name: "Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_count", Name: "Cell Count", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_voltage_min", Name: "Min Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_max", Name: "Max Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_delta", Name: "Cell Voltage Delta", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "mV", Precision: model.IntPtr(0)},
		{ID: "temperature_max", Name: "Max Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)},
		{ID: "temperature_min", Name: "Min Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)},
		{ID: "mosfet_temperature", Name: "MOSFET Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)},
	}
}

func (d *Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.client == nil {
		c, err := ydt1363.Open(d.cfg.Connection, meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.client = c
	}
	resp, err := d.client.Exchange(ctx, ydt1363.Frame{
		Ver:  0x20,
		Adr:  d.addr,
		CID1: 0x46,
		CID2: 0x51,
	})
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("seplos probe 0x51: %w", err)
	}
	info := model.DeviceInfo{
		Manufacturer: meta.Manufacturer,
		Model:        meta.Name,
	}
	if s := cleanASCII(resp.Info); s != "" {
		info.Model = s
	}
	return info, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("seplos: not connected")
	}
	resp, err := d.client.Exchange(ctx, ydt1363.Frame{
		Ver:  0x20,
		Adr:  d.addr,
		CID1: 0x46,
		CID2: 0x42,
		Info: []byte{d.addr},
	})
	if err != nil {
		return model.Reading{}, fmt.Errorf("seplos poll 0x42: %w", err)
	}
	vals, err := parseTelemetry(resp.Info)
	if err != nil {
		return model.Reading{}, err
	}
	return model.Reading{Timestamp: time.Now().UTC(), Values: vals}, nil
}

func (d *Driver) Write(_ context.Context, entityID string, _ any) error {
	return fmt.Errorf("seplos: entity %q is read-only", entityID)
}

func (d *Driver) Close() error {
	if d.client != nil {
		err := d.client.Close()
		d.client = nil
		return err
	}
	return nil
}

func parseTelemetry(info []byte) (map[string]any, error) {
	if len(info) < 4 {
		return nil, fmt.Errorf("seplos: telemetry payload too short (%d bytes)", len(info))
	}
	off := 2 // infoflag + pack addr
	cellCount := int(info[off])
	off++
	if off+cellCount*2+1 > len(info) {
		return nil, fmt.Errorf("seplos: truncated cells (count=%d)", cellCount)
	}

	var minCell, maxCell uint16 = 0xFFFF, 0
	for range cellCount {
		mv := binary.BigEndian.Uint16(info[off : off+2])
		off += 2
		if mv < minCell {
			minCell = mv
		}
		if mv > maxCell {
			maxCell = mv
		}
	}

	tempCount := int(info[off])
	off++
	if off+tempCount*2+19 > len(info) {
		return nil, fmt.Errorf("seplos: truncated temps/pack fields")
	}

	minTemp, maxTemp := 999.0, -999.0
	var mosTemp float64
	for i := range tempCount {
		raw := binary.BigEndian.Uint16(info[off : off+2])
		off += 2
		c := roundTo((float64(raw)-2731.0)*0.1, 1)
		if i < 4 {
			if c < minTemp {
				minTemp = c
			}
			if c > maxTemp {
				maxTemp = c
			}
		} else if i == tempCount-1 {
			mosTemp = c
		}
	}

	current := roundTo(float64(int16(binary.BigEndian.Uint16(info[off:off+2])))*0.01, 2)
	off += 2
	voltage := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.01, 2)
	off += 2
	remainAh := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.01, 2)
	off += 2
	off++ // custom byte
	totalAh := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.01, 2)
	off += 2
	soc := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.1, 1)
	off += 2
	off += 2 // rated capacity
	cycles := binary.BigEndian.Uint16(info[off : off+2])
	off += 2
	soh := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.1, 1)
	off += 2
	portVoltage := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.01, 2)

	vals := map[string]any{
		"battery_voltage":    voltage,
		"port_voltage":       portVoltage,
		"battery_current":    current,
		"battery_power":      roundTo(voltage*current, 1),
		"battery_soc":        soc,
		"battery_soh":        soh,
		"remaining_capacity": remainAh,
		"total_capacity":     totalAh,
		"cycle_count":        int(cycles),
		"cell_count":         cellCount,
		"temperature_max":    maxTemp,
		"temperature_min":    minTemp,
		"mosfet_temperature": mosTemp,
	}
	if cellCount > 0 {
		vals["cell_voltage_min"] = roundTo(float64(minCell)*0.001, 3)
		vals["cell_voltage_max"] = roundTo(float64(maxCell)*0.001, 3)
		vals["cell_voltage_delta"] = int(maxCell - minCell)
	}
	return vals, nil
}

func cleanASCII(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c >= 0x20 && c <= 0x7E {
			sb.WriteByte(c)
		}
	}
	return strings.TrimSpace(sb.String())
}

func roundTo(v float64, prec int) float64 {
	pow := math.Pow(10, float64(prec))
	return math.Round(v*pow) / pow
}

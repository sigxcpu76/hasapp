package pylontech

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
		return &Driver{
			cfg:  cfg,
			addr: cfg.Connection.EffectiveSlaveID(meta.DefaultSlaveID),
		}, nil
	})
}

var meta = driver.Metadata{
	ID:           "pylontech_rs485",
	Name:         "Pylontech BMS (RS485)",
	Manufacturer: "Pylontech",
	Category:     model.CategoryBattery,
	Description:  "Pylontech US2000/US3000/US5000/UP5000 battery packs over RS485 (YD/T 1363.3 protocol, default pack address 2).",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
	},
	DefaultBaud:    9600,
	DefaultSlaveID: 2,
}

// Driver communicates with Pylontech battery modules over RS485.
type Driver struct {
	cfg    model.DeviceConfig
	addr   uint8
	client *ydt1363.Client
}

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	return []model.Entity{
		{ID: "battery_voltage", Name: "Pack Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "battery_current", Name: "Pack Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)},
		{ID: "battery_power", Name: "Pack Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)},
		{ID: "battery_soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(1)},
		{ID: "remaining_capacity", Name: "Remaining Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", Precision: model.IntPtr(2)},
		{ID: "total_capacity", Name: "Total Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: model.IntPtr(2)},
		{ID: "cycle_count", Name: "Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_count", Name: "Cell Count", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "cell_voltage_min", Name: "Min Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_max", Name: "Max Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(3)},
		{ID: "cell_voltage_delta", Name: "Cell Voltage Delta", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "mV", Precision: model.IntPtr(0)},
		{ID: "bms_temperature", Name: "BMS Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)},
		{ID: "temperature_max", Name: "Max Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)},
		{ID: "temperature_min", Name: "Min Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)},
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

	info := model.DeviceInfo{
		Manufacturer: meta.Manufacturer,
		Model:        meta.Name,
	}

	// Probe with manufacturer info (CID2=0x51).
	resp, err := d.client.Exchange(ctx, ydt1363.Frame{
		Ver:  0x20,
		Adr:  d.addr,
		CID1: 0x46,
		CID2: 0x51,
	})
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("pylontech probe 0x51: %w", err)
	}
	if len(resp.Info) >= 10 {
		devName := cleanASCII(resp.Info[:10])
		if devName != "" {
			info.Model = devName
		}
	}

	// Optional serial number query (CID2=0x93).
	if snResp, err := d.client.Exchange(ctx, ydt1363.Frame{
		Ver:  0x20,
		Adr:  d.addr,
		CID1: 0x46,
		CID2: 0x93,
		Info: []byte{d.addr},
	}); err == nil && len(snResp.Info) > 1 {
		info.SerialNumber = cleanASCII(snResp.Info[1:])
	}

	return info, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("pylontech: not connected")
	}
	resp, err := d.client.Exchange(ctx, ydt1363.Frame{
		Ver:  0x20,
		Adr:  d.addr,
		CID1: 0x46,
		CID2: 0x42,
		Info: []byte{d.addr},
	})
	if err != nil {
		return model.Reading{}, fmt.Errorf("pylontech poll 0x42: %w", err)
	}
	vals, err := parseAnalogInfo(resp.Info)
	if err != nil {
		return model.Reading{}, err
	}
	return model.Reading{Timestamp: time.Now().UTC(), Values: vals}, nil
}

func (d *Driver) Write(_ context.Context, entityID string, _ any) error {
	return fmt.Errorf("pylontech: entity %q is read-only", entityID)
}

func (d *Driver) Close() error {
	if d.client != nil {
		err := d.client.Close()
		d.client = nil
		return err
	}
	return nil
}

// parseAnalogInfo decodes the Pylontech RS485 CID2=0x42 INFO binary payload.
func parseAnalogInfo(info []byte) (map[string]any, error) {
	if len(info) < 4 {
		return nil, fmt.Errorf("pylontech: analog payload too short (%d bytes)", len(info))
	}
	off := 2 // skip infoflag + pack address
	cellCount := int(info[off])
	off++
	if off+cellCount*2+1 > len(info) {
		return nil, fmt.Errorf("pylontech: truncated cell voltages (count=%d)", cellCount)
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
	if off+tempCount*2+11 > len(info) {
		return nil, fmt.Errorf("pylontech: truncated temperatures/pack fields (tempCount=%d)", tempCount)
	}

	var bmsTemp, minTemp, maxTemp float64
	minTemp = 999
	maxTemp = -999
	for i := range tempCount {
		raw := binary.BigEndian.Uint16(info[off : off+2])
		off += 2
		c := roundTo((float64(raw)-2731.0)*0.1, 1)
		if i == 0 {
			bmsTemp = c
		} else {
			if c < minTemp {
				minTemp = c
			}
			if c > maxTemp {
				maxTemp = c
			}
		}
	}
	if tempCount == 1 {
		minTemp, maxTemp = bmsTemp, bmsTemp
	}

	current := roundTo(float64(int16(binary.BigEndian.Uint16(info[off:off+2])))*0.01, 2)
	off += 2
	voltage := roundTo(float64(binary.BigEndian.Uint16(info[off:off+2]))*0.001, 3)
	off += 2
	remainAh := float64(binary.BigEndian.Uint16(info[off:off+2])) * 0.001
	off += 2
	userDef := info[off]
	off++
	totalAh := float64(binary.BigEndian.Uint16(info[off:off+2])) * 0.001
	off += 2
	cycles := binary.BigEndian.Uint16(info[off : off+2])
	off += 2

	// Extended 24-bit capacity fields for >65Ah modules (e.g. US3000C / US5000).
	if userDef == 0x04 && off+6 <= len(info) {
		rem24 := uint32(info[off])<<16 | uint32(info[off+1])<<8 | uint32(info[off+2])
		tot24 := uint32(info[off+3])<<16 | uint32(info[off+4])<<8 | uint32(info[off+5])
		remainAh = float64(rem24) * 0.001
		totalAh = float64(tot24) * 0.001
	}

	soc := 0.0
	if totalAh > 0 {
		soc = roundTo((remainAh/totalAh)*100.0, 1)
	}

	vals := map[string]any{
		"battery_voltage":    voltage,
		"battery_current":    current,
		"battery_power":      roundTo(voltage*current, 1),
		"battery_soc":        soc,
		"remaining_capacity": roundTo(remainAh, 2),
		"total_capacity":     roundTo(totalAh, 2),
		"cycle_count":        int(cycles),
		"cell_count":         cellCount,
		"bms_temperature":    bmsTemp,
		"temperature_max":    maxTemp,
		"temperature_min":    minTemp,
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

package goodwe

import (
	"context"
	"fmt"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/driver/modbusmap"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/modbus"
)

func init() {
	driver.Register(metaET, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return newDriver(cfg, metaET, regsET()), nil
	})
}

var metaET = driver.Metadata{
	ID:           "goodwe_et",
	Name:         "GoodWe Hybrid (ET / EH / BT / BH)",
	Manufacturer: "GoodWe",
	Category:     model.CategoryInverter,
	Description:  "GoodWe ET, EH, BT, and BH hybrid inverters over Modbus RTU or Modbus TCP (default unit ID 247 / 0xF7).",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnTCP,
	},
	DefaultBaud:    9600,
	DefaultSlaveID: 247,
}

type Driver struct {
	cfg     model.DeviceConfig
	meta    driver.Metadata
	slaveID uint8
	client  modbus.Client
	runner  *modbusmap.Runner
}

func newDriver(cfg model.DeviceConfig, meta driver.Metadata, defs []modbusmap.RegisterDef) *Driver {
	return &Driver{
		cfg:     cfg,
		meta:    meta,
		slaveID: cfg.Connection.EffectiveSlaveID(meta.DefaultSlaveID),
		runner:  modbusmap.NewRunner(defs, 45, 12),
	}
}

func (d *Driver) Metadata() driver.Metadata { return d.meta }
func (d *Driver) Entities() []model.Entity  { return d.runner.Entities() }

func (d *Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.client == nil {
		c, err := modbus.NewClient(d.cfg.Connection, d.meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.client = c
	}
	sn, err := modbusmap.ReadASCII(ctx, d.client, d.slaveID, 35003, 8)
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("probe goodwe serial: %w", err)
	}
	modelStr, _ := modbusmap.ReadASCII(ctx, d.client, d.slaveID, 35011, 5)
	if modelStr == "" {
		modelStr = d.meta.Name
	}
	return model.DeviceInfo{
		Manufacturer: d.meta.Manufacturer,
		Model:        modelStr,
		SerialNumber: sn,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("goodwe: not connected")
	}
	return d.runner.Poll(ctx, d.client, d.slaveID)
}

func (d *Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.client == nil {
		return fmt.Errorf("goodwe: not connected")
	}
	return d.runner.Write(ctx, d.client, d.slaveID, entityID, value)
}

func (d *Driver) Close() error {
	if d.client != nil {
		err := d.client.Close()
		d.client = nil
		return err
	}
	return nil
}

var workModeEnum = map[uint16]string{
	0: "Wait",
	1: "On-Grid",
	2: "Off-Grid",
	3: "Fault",
}

var opModeEnum = map[uint16]string{
	0: "General",
	1: "Off-Grid",
	2: "Backup",
	3: "Eco",
}

var opModeOptions = []string{"General", "Off-Grid", "Backup", "Eco"}

func regsET() []modbusmap.RegisterDef {
	return []modbusmap.RegisterDef{
		// PV strings (35103+)
		{Entity: model.Entity{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 35103, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 35104, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 35105, ValType: modbusmap.Uint32BE},
		{Entity: model.Entity{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 35107, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_current", Name: "PV2 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 35108, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 35109, ValType: modbusmap.Uint32BE},

		// Grid, Load, Battery (35121..35194)
		{Entity: model.Entity{ID: "grid_voltage_l1", Name: "Grid Voltage L1", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 35121, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(2)}, Address: 35123, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "grid_power", Name: "Grid Active Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 35139, ValType: modbusmap.Int32BE},
		{Entity: model.Entity{ID: "load_power", Name: "Total Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 35171, ValType: modbusmap.Int32BE},
		{Entity: model.Entity{ID: "inverter_temperature", Name: "Inverter Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)}, Address: 35174, ValType: modbusmap.Int16, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 35180, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 35181, ValType: modbusmap.Int16, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 35182, ValType: modbusmap.Int32BE},
		{Entity: model.Entity{ID: "inverter_state", Name: "Work Mode", Component: model.ComponentSensor, Icon: "mdi:solar-power"}, Address: 35187, ValType: modbusmap.Enum, EnumMap: workModeEnum},
		{Entity: model.Entity{ID: "total_pv_energy", Name: "Total PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 35191, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "day_pv_energy", Name: "Daily PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 35193, ValType: modbusmap.Uint32BE, Scale: 0.1},

		// BMS info (37000+)
		{Entity: model.Entity{ID: "battery_temperature", Name: "Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)}, Address: 37003, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)}, Address: 37007, ValType: modbusmap.Uint16},

		// Writable settings
		{Entity: model.Entity{ID: "backup_output_enabled", Name: "Backup Output Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Enable EPS / backup load output (reg 45222)."}, Address: 45222, ValType: modbusmap.Bool},
		{Entity: model.Entity{ID: "on_grid_dod", Name: "On-Grid Depth of Discharge", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum battery discharge depth while grid-tied (reg 45353).", Min: 10, Max: 90, Step: 1, Precision: model.IntPtr(0)}, Address: 45353, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "operation_mode", Name: "Operation Mode", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Inverter operating mode (reg 47511).", Options: opModeOptions}, Address: 47511, ValType: modbusmap.Enum, EnumMap: opModeEnum},
		{Entity: model.Entity{ID: "grid_export_limit_enabled", Name: "Grid Export Limit Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Enforce maximum power exported to the utility grid (reg 47515)."}, Address: 47515, ValType: modbusmap.Bool},
		{Entity: model.Entity{ID: "grid_export_limit_power", Name: "Grid Export Limit Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Power ceiling for grid export when export limit is enabled (reg 47516).", Min: 0, Max: 20000, Step: 100, Precision: model.IntPtr(0)}, Address: 47516, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "fast_charge_enabled", Name: "Fast Charge Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Enable immediate grid fast-charging (reg 47545)."}, Address: 47545, ValType: modbusmap.Bool},
		{Entity: model.Entity{ID: "fast_charge_power", Name: "Fast Charge Power", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Fast charge power percentage (reg 47546).", Min: 0, Max: 100, Step: 5, Precision: model.IntPtr(0)}, Address: 47546, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "fast_charge_stop_soc", Name: "Fast Charge Stop SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Target SOC to stop fast charging (reg 47547).", Min: 10, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 47547, ValType: modbusmap.Uint16},
	}
}

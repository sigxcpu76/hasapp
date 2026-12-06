package growatt

import (
	"context"
	"fmt"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/driver/modbusmap"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/modbus"
)

func init() {
	driver.Register(metaSPH, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return newDriver(cfg, metaSPH, regsSPH()), nil
	})
}

var metaSPH = driver.Metadata{
	ID:           "growatt_sph",
	Name:         "Growatt Hybrid / Storage (SPH / SPA / MIN / MOD)",
	Manufacturer: "Growatt",
	Category:     model.CategoryInverter,
	Description:  "Growatt SPH, SPA, MIN, and MOD inverters using Growatt Modbus RTU/TCP v1.24 (Input regs 0x04 + Holding regs 0x03/0x06).",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnTCP,
	},
	DefaultBaud:    9600,
	DefaultSlaveID: 1,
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
		runner:  modbusmap.NewRunner(defs, 45, 10),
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
	sn, err := modbusmap.ReadASCII(ctx, d.client, d.slaveID, 23, 5)
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("probe growatt serial: %w", err)
	}
	fw, _ := modbusmap.ReadASCII(ctx, d.client, d.slaveID, 9, 3)
	return model.DeviceInfo{
		Manufacturer:    d.meta.Manufacturer,
		Model:           d.meta.Name,
		SerialNumber:    sn,
		FirmwareVersion: fw,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("growatt: not connected")
	}
	return d.runner.Poll(ctx, d.client, d.slaveID)
}

func (d *Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.client == nil {
		return fmt.Errorf("growatt: not connected")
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

var statusEnum = map[uint16]string{
	0: "Waiting",
	1: "Normal",
	3: "Fault",
	5: "PV + Battery",
	6: "Battery Only",
	7: "Grid + Battery",
	8: "Bypass",
}

var priorityEnum = map[uint16]string{
	0: "Load First",
	1: "Battery First",
	2: "Grid First",
}

var priorityOptions = []string{"Load First", "Battery First", "Grid First"}

func regsSPH() []modbusmap.RegisterDef {
	return []modbusmap.RegisterDef{
		// Input registers (FC 0x04) — Inverter & PV telemetry
		{Entity: model.Entity{ID: "inverter_state", Name: "Inverter State", Component: model.ComponentSensor, Icon: "mdi:solar-power"}, Address: 0, RegType: modbusmap.Input, ValType: modbusmap.Enum, EnumMap: statusEnum},
		{Entity: model.Entity{ID: "pv_total_power", Name: "PV Total Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 1, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 3, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 4, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 5, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 7, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_current", Name: "PV2 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 8, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 9, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},

		// AC Output / Grid
		{Entity: model.Entity{ID: "inverter_power", Name: "Inverter Output Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 35, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(2)}, Address: 37, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "grid_voltage", Name: "Grid Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 38, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_current", Name: "Grid Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 39, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_pv_energy", Name: "Daily PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 53, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "total_pv_energy", Name: "Total PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 55, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "inverter_temperature", Name: "Inverter Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)}, Address: 93, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},

		// Battery & Storage registers (1000+ range on SPH/SPA)
		{Entity: model.Entity{ID: "battery_discharge_power", Name: "Battery Discharge Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 1009, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_charge_power", Name: "Battery Charge Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 1011, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 1013, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)}, Address: 1014, RegType: modbusmap.Input, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "grid_import_power", Name: "Grid Import Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 1021, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_export_power", Name: "Grid Export Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 1029, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "load_power", Name: "Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(1)}, Address: 1037, RegType: modbusmap.Input, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_temperature", Name: "Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)}, Address: 1040, RegType: modbusmap.Input, ValType: modbusmap.Uint16, Scale: 0.1},

		// Writable Holding registers (FC 0x03 / 0x06)
		{Entity: model.Entity{ID: "inverter_enabled", Name: "Inverter On/Off", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Export", Description: "Enable or put inverter into standby (holding reg 0).", RequiresConfirm: true}, Address: 0, RegType: modbusmap.Holding, ValType: modbusmap.Bool},
		{Entity: model.Entity{ID: "export_limit_enabled", Name: "Export Limit Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Export", Description: "Enable grid export power limit (holding reg 122)."}, Address: 122, RegType: modbusmap.Holding, ValType: modbusmap.Bool},
		{Entity: model.Entity{ID: "export_limit_rate", Name: "Export Limit Rate", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "System & Export", Description: "Maximum grid export percentage of rated power (holding reg 123).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(1)}, Address: 123, RegType: modbusmap.Holding, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "work_mode", Name: "Priority Mode", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Primary inverter operating priority (holding reg 1044).", Options: priorityOptions}, Address: 1044, RegType: modbusmap.Holding, ValType: modbusmap.Enum, EnumMap: priorityEnum},
		{Entity: model.Entity{ID: "discharge_power_rate", Name: "Discharge Power Rate", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum battery discharge power percentage.", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 1070, RegType: modbusmap.Holding, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "discharge_stop_soc", Name: "Discharge Stop SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Minimum battery SOC before stopping discharge.", Min: 10, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 1071, RegType: modbusmap.Holding, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "charge_power_rate", Name: "Charge Power Rate", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum battery charge power percentage.", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 1090, RegType: modbusmap.Holding, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "charge_stop_soc", Name: "Charge Stop SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Target SOC to stop battery charging.", Min: 10, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 1091, RegType: modbusmap.Holding, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "grid_charge_enabled", Name: "AC Charge Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Allow battery charging from utility AC grid."}, Address: 1092, RegType: modbusmap.Holding, ValType: modbusmap.Bool},
	}
}

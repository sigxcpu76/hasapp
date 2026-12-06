package deye

import (
	"context"
	"fmt"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/driver/modbusmap"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/modbus"
)

func init() {
	driver.Register(meta1P, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return newDriver(cfg, meta1P, regs1P())
	})
	driver.Register(meta3P, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return newDriver(cfg, meta3P, regs3P())
	})
}

var meta1P = driver.Metadata{
	ID:           "deye_1p",
	Name:         "Deye / Sunsynk / Sol-Ark (1-Phase Hybrid)",
	Manufacturer: "Deye / Sunsynk / Sol-Ark",
	Category:     model.CategoryInverter,
	Description:  "Single-phase hybrid inverters (SUN-SG04LP1, Sunsynk 3.6-8kW, Sol-Ark 12K/15K) over Modbus RTU or TCP.",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnTCP,
	},
	DefaultBaud:    9600,
	DefaultSlaveID: 1,
}

var meta3P = driver.Metadata{
	ID:           "deye_3p",
	Name:         "Deye / Sunsynk / Sol-Ark (3-Phase Hybrid)",
	Manufacturer: "Deye / Sunsynk / Sol-Ark",
	Category:     model.CategoryInverter,
	Description:  "Three-phase hybrid inverters (SUN-SG04LP3 / SG01HP3, Sunsynk 12kW+) over Modbus RTU or TCP.",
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

func newDriver(cfg model.DeviceConfig, meta driver.Metadata, defs []modbusmap.RegisterDef) (*Driver, error) {
	return &Driver{
		cfg:     cfg,
		meta:    meta,
		slaveID: cfg.Connection.EffectiveSlaveID(meta.DefaultSlaveID),
		runner:  modbusmap.NewRunner(defs, 45, 10),
	}, nil
}

func (d *Driver) Metadata() driver.Metadata { return d.meta }
func (d *Driver) Entities() []model.Entity  { return d.runner.Entities() }

func (d *Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.client == nil {
		client, err := modbus.NewClient(d.cfg.Connection, d.meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.client = client
	}

	sn, err := modbusmap.ReadASCII(ctx, d.client, d.slaveID, 3, 5)
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("probe deye serial number: %w", err)
	}
	return model.DeviceInfo{
		Manufacturer: d.meta.Manufacturer,
		Model:        d.meta.Name,
		SerialNumber: sn,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("driver not connected")
	}
	return d.runner.Poll(ctx, d.client, d.slaveID)
}

func (d *Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.client == nil {
		return fmt.Errorf("driver not connected")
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

var runStateEnum = map[uint16]string{
	0: "Standby",
	1: "Self-Check",
	2: "Normal",
	3: "Alarm",
	4: "Fault",
}

var workModeEnum = map[uint16]string{
	0: "Selling First",
	1: "Zero Export to Load",
	2: "Zero Export to CT",
}

var workModeOptions = []string{"Selling First", "Zero Export to Load", "Zero Export to CT"}

var genPortModeEnum = map[uint16]string{
	0: "Generator Input",
	1: "Smart Load Output",
	2: "Microinverter Input",
}

var genPortModeOptions = []string{"Generator Input", "Smart Load Output", "Microinverter Input"}

// regs1P defines the Deye/Sunsynk 1-phase hybrid Modbus holding register map.
func regs1P() []modbusmap.RegisterDef {
	return []modbusmap.RegisterDef{
		// Status & temperatures
		{Entity: model.Entity{ID: "inverter_state", Name: "Inverter State", Component: model.ComponentSensor, Icon: "mdi:solar-power"}, Address: 59, ValType: modbusmap.Enum, EnumMap: runStateEnum},
		{Entity: model.Entity{ID: "dc_temperature", Name: "DC Transformer Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)}, Address: 90, ValType: modbusmap.Uint16, Scale: 0.1, Offset: -100},
		{Entity: model.Entity{ID: "radiator_temperature", Name: "Radiator Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)}, Address: 91, ValType: modbusmap.Uint16, Scale: 0.1, Offset: -100},

		// Daily & total energy
		{Entity: model.Entity{ID: "day_battery_charge", Name: "Daily Battery Charge", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 70, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_battery_discharge", Name: "Daily Battery Discharge", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 71, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_grid_import", Name: "Daily Grid Import", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 76, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_grid_export", Name: "Daily Grid Export", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 77, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_load_energy", Name: "Daily Load Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 84, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "total_pv_energy", Name: "Total PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 96, ValType: modbusmap.Uint32LE, Scale: 0.1},
		{Entity: model.Entity{ID: "day_pv_energy", Name: "Daily PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 108, ValType: modbusmap.Uint16, Scale: 0.1},

		// PV strings
		{Entity: model.Entity{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 109, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 110, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 111, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_current", Name: "PV2 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 112, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 186, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 187, ValType: modbusmap.Uint16},

		// Grid, Inverter, Load
		{Entity: model.Entity{ID: "grid_voltage", Name: "Grid Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 150, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_power", Name: "Grid Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 169, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "inverter_power", Name: "Inverter Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 175, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "load_power", Name: "Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 178, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(2)}, Address: 192, ValType: modbusmap.Uint16, Scale: 0.01},

		// Battery
		{Entity: model.Entity{ID: "battery_temperature", Name: "Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)}, Address: 182, ValType: modbusmap.Uint16, Scale: 0.1, Offset: -100},
		{Entity: model.Entity{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(2)}, Address: 183, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)}, Address: 184, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 190, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)}, Address: 191, ValType: modbusmap.Int16, Scale: 0.01},

		// Writable inverter settings
		{Entity: model.Entity{ID: "absorption_voltage", Name: "Absorption Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery absorption charge voltage (reg 202).", Min: 38.0, Max: 61.0, Step: 0.1, Precision: model.IntPtr(2)}, Address: 202, ValType: modbusmap.Uint16, Scale: 0.01, WriteFC: 0x10},
		{Entity: model.Entity{ID: "float_voltage", Name: "Float Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery float maintenance voltage (reg 203).", Min: 38.0, Max: 61.0, Step: 0.1, Precision: model.IntPtr(2)}, Address: 203, ValType: modbusmap.Uint16, Scale: 0.01, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_capacity_ah", Name: "Battery Capacity", Component: model.ComponentNumber, Unit: "Ah", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Configured nominal battery bank capacity (reg 204).", Min: 0, Max: 2000, Step: 10, Precision: model.IntPtr(0)}, Address: 204, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "max_charge_current", Name: "Max Battery Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum combined solar and grid battery charge current (reg 210).", Min: 0, Max: 185, Step: 1, Precision: model.IntPtr(0)}, Address: 210, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "max_discharge_current", Name: "Max Battery Discharge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum allowed battery discharge current (reg 211).", Min: 0, Max: 185, Step: 1, Precision: model.IntPtr(0)}, Address: 211, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_shutdown_soc", Name: "Battery Shutdown SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Low SOC cutoff point (reg 217).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 217, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_restart_soc", Name: "Battery Restart SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "SOC recovery point after shutdown (reg 218).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 218, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_low_soc", Name: "Battery Low Alarm SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Low battery warning SOC threshold (reg 219).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 219, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "grid_charge_current", Name: "Grid Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "AC grid charging current limit when grid charge is enabled (reg 230).", Min: 0, Max: 185, Step: 1, Precision: model.IntPtr(0)}, Address: 230, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "grid_charge_start_soc", Name: "Grid Charge Start SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery SOC below which grid charging starts (reg 231).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 231, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "grid_charge_enabled", Name: "Grid Charge Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Allow inverter to charge battery from utility grid (reg 232)."}, Address: 232, ValType: modbusmap.Bool, WriteFC: 0x10},
		{Entity: model.Entity{ID: "zero_export_power", Name: "Zero Export Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Target grid import buffer in Zero Export mode (reg 243).", Min: 0, Max: 500, Step: 10, Precision: model.IntPtr(0)}, Address: 243, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "work_mode", Name: "Work Mode", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Primary energy routing priority (reg 244).", Options: workModeOptions}, Address: 244, ValType: modbusmap.Enum, EnumMap: workModeEnum, WriteFC: 0x10},
		{Entity: model.Entity{ID: "max_export_power", Name: "Max Solar Export Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Maximum power allowed to feed back to the utility grid (reg 245).", Min: 0, Max: 15000, Step: 100, Precision: model.IntPtr(0)}, Address: 245, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "solar_export_enabled", Name: "Solar Export Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Enable feeding excess solar generation to the grid (reg 247)."}, Address: 247, ValType: modbusmap.Bool, WriteFC: 0x10},
		{Entity: model.Entity{ID: "time_of_use_enabled", Name: "Time of Use Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Time of Use", Description: "Enable scheduled Time-of-Use battery SOC/power targets (reg 248)."}, Address: 248, ValType: modbusmap.Bool, WriteFC: 0x10},
	}
}

// regs3P defines the Deye/Sunsynk 3-phase hybrid Modbus holding register map
// verified against the official Deye 3-Phase Hybrid Modbus RTU specification (V100).
func regs3P() []modbusmap.RegisterDef {
	return []modbusmap.RegisterDef{
		// Writable inverter settings (regs 60-499, FC 0x10 per Deye 3P spec)
		{Entity: model.Entity{ID: "absorption_voltage", Name: "Absorption Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery absorption charge voltage (reg 100).", Min: 38.0, Max: 61.0, Step: 0.1, Precision: model.IntPtr(2)}, Address: 100, ValType: modbusmap.Uint16, Scale: 0.01, WriteFC: 0x10},
		{Entity: model.Entity{ID: "float_voltage", Name: "Float Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery float maintenance voltage (reg 101).", Min: 38.0, Max: 61.0, Step: 0.1, Precision: model.IntPtr(2)}, Address: 101, ValType: modbusmap.Uint16, Scale: 0.01, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_capacity_ah", Name: "Battery Capacity", Component: model.ComponentNumber, Unit: "Ah", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Configured nominal battery bank capacity (reg 102).", Min: 0, Max: 2000, Step: 10, Precision: model.IntPtr(0)}, Address: 102, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "zero_export_power", Name: "Zero Export Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Target grid import buffer in Zero Export mode (reg 104).", Min: 0, Max: 500, Step: 10, Precision: model.IntPtr(0)}, Address: 104, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "max_charge_current", Name: "Max Battery Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum combined solar and grid battery charge current (reg 108).", Min: 0, Max: 240, Step: 1, Precision: model.IntPtr(0)}, Address: 108, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "max_discharge_current", Name: "Max Battery Discharge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum allowed battery discharge current (reg 109).", Min: 0, Max: 240, Step: 1, Precision: model.IntPtr(0)}, Address: 109, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_shutdown_soc", Name: "Battery Shutdown SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Low SOC cutoff point (reg 115).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 115, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_restart_soc", Name: "Battery Restart SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "SOC recovery point after shutdown (reg 116).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 116, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "battery_low_soc", Name: "Battery Low Alarm SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Low battery warning SOC threshold (reg 117).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 117, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "gen_charge_current", Name: "Generator Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Generator & Smart Load", Description: "Battery charging current from generator port (reg 125).", Min: 0, Max: 185, Step: 1, Precision: model.IntPtr(0)}, Address: 125, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "grid_charge_start_soc", Name: "Grid Charge Start SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery SOC below which grid charging starts (reg 127).", Min: 0, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 127, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "grid_charge_current", Name: "Grid Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "AC grid charging current limit when grid charge is enabled (reg 128).", Min: 0, Max: 240, Step: 1, Precision: model.IntPtr(0)}, Address: 128, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "gen_charge_enabled", Name: "Generator Charge Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Generator & Smart Load", Description: "Allow battery charging from generator input (reg 129)."}, Address: 129, ValType: modbusmap.Bool, WriteFC: 0x10},
		{Entity: model.Entity{ID: "grid_charge_enabled", Name: "Grid Charge Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Allow inverter to charge battery from utility grid (reg 130)."}, Address: 130, ValType: modbusmap.Bool, WriteFC: 0x10},
		{Entity: model.Entity{ID: "gen_port_mode", Name: "GEN Port Mode", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Generator & Smart Load", Description: "Function of auxiliary GEN port (reg 133).", Options: genPortModeOptions}, Address: 133, ValType: modbusmap.Enum, EnumMap: genPortModeEnum, WriteFC: 0x10},
		{Entity: model.Entity{ID: "work_mode", Name: "Work Mode", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Primary energy routing priority (reg 142).", Options: workModeOptions}, Address: 142, ValType: modbusmap.Enum, EnumMap: workModeEnum, WriteFC: 0x10},
		{Entity: model.Entity{ID: "max_export_power", Name: "Max Solar Export Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Maximum power allowed to feed back to the utility grid (reg 143).", Min: 0, Max: 25000, Step: 100, Precision: model.IntPtr(0)}, Address: 143, ValType: modbusmap.Uint16, WriteFC: 0x10},
		{Entity: model.Entity{ID: "solar_export_enabled", Name: "Solar Export Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Enable feeding excess solar generation to the grid (reg 145)."}, Address: 145, ValType: modbusmap.Bool, WriteFC: 0x10},
		{Entity: model.Entity{ID: "time_of_use_enabled", Name: "Time of Use Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Time of Use", Description: "Time-of-Use selling bit 0 enable flag (reg 146)."}, Address: 146, ValType: modbusmap.Bool, BitMask: 0x0001, WriteFC: 0x10},

		// Status & energy
		{Entity: model.Entity{ID: "inverter_state", Name: "Inverter State", Component: model.ComponentSensor, Icon: "mdi:solar-power"}, Address: 500, ValType: modbusmap.Enum, EnumMap: runStateEnum},
		{Entity: model.Entity{ID: "day_battery_charge", Name: "Daily Battery Charge", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 514, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_battery_discharge", Name: "Daily Battery Discharge", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 515, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_grid_import", Name: "Daily Grid Import", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 520, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_grid_export", Name: "Daily Grid Export", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 521, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_load_energy", Name: "Daily Load Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 526, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "day_pv_energy", Name: "Daily PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 529, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "total_pv_energy", Name: "Total PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 534, ValType: modbusmap.Uint32LE, Scale: 0.1},
		{Entity: model.Entity{ID: "dc_temperature", Name: "DC Transformer Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)}, Address: 540, ValType: modbusmap.Uint16, Scale: 0.1, Offset: -100},
		{Entity: model.Entity{ID: "radiator_temperature", Name: "Radiator Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(1)}, Address: 541, ValType: modbusmap.Uint16, Scale: 0.1, Offset: -100},

		// Battery
		{Entity: model.Entity{ID: "battery_temperature", Name: "Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(1)}, Address: 586, ValType: modbusmap.Uint16, Scale: 0.1, Offset: -100},
		{Entity: model.Entity{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(2)}, Address: 587, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)}, Address: 588, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 590, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)}, Address: 591, ValType: modbusmap.Int16, Scale: 0.01},

		// Grid, Inverter, Load, UPS & Gen Port (per-phase + totals)
		{Entity: model.Entity{ID: "grid_voltage_l1", Name: "Grid Voltage L1", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 598, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_voltage_l2", Name: "Grid Voltage L2", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 599, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_voltage_l3", Name: "Grid Voltage L3", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 600, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(2)}, Address: 609, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "grid_power_l1", Name: "Grid Power L1", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 622, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "grid_power_l2", Name: "Grid Power L2", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 623, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "grid_power_l3", Name: "Grid Power L3", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 624, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "grid_power", Name: "Grid Total Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 625, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "inverter_power_l1", Name: "Inverter Power L1", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 633, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "inverter_power_l2", Name: "Inverter Power L2", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 634, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "inverter_power_l3", Name: "Inverter Power L3", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 635, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "inverter_power", Name: "Inverter Total Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 636, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "ups_load_power", Name: "UPS / Backup Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 643, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "load_power_l1", Name: "Load Power L1", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 650, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "load_power_l2", Name: "Load Power L2", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 651, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "load_power_l3", Name: "Load Power L3", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 652, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "load_power", Name: "Load Total Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 653, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "load_frequency", Name: "Load Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(2)}, Address: 655, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "gen_port_power", Name: "GEN / Smart Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 667, ValType: modbusmap.Int16},

		// PV strings (MPPT 1-4)
		{Entity: model.Entity{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 672, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 673, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "pv3_power", Name: "PV3 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 674, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "pv4_power", Name: "PV4 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 675, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 676, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 677, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 678, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_current", Name: "PV2 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)}, Address: 679, ValType: modbusmap.Uint16, Scale: 0.1},
	}
}

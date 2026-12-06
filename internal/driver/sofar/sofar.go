package sofar

import (
	"context"
	"fmt"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/driver/modbusmap"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/modbus"
)

func init() {
	driver.Register(metaHYD, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return newDriver(cfg, metaHYD, regsHYD()), nil
	})
}

var metaHYD = driver.Metadata{
	ID:           "sofar_hyd",
	Name:         "Sofar Solar Hybrid (HYD-EP / HYD-KTL G3)",
	Manufacturer: "Sofar Solar",
	Category:     model.CategoryInverter,
	Description:  "Sofar HYD-EP (1-phase) and HYD-KTL-3PH (G3) hybrid inverters over Modbus RTU or TCP.",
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
		runner:  modbusmap.NewRunner(defs, 40, 12),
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
	sn, err := modbusmap.ReadASCII(ctx, d.client, d.slaveID, 0x0445, 8)
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("probe sofar serial: %w", err)
	}
	return model.DeviceInfo{
		Manufacturer: d.meta.Manufacturer,
		Model:        d.meta.Name,
		SerialNumber: sn,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("sofar: not connected")
	}
	return d.runner.Poll(ctx, d.client, d.slaveID)
}

func (d *Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.client == nil {
		return fmt.Errorf("sofar: not connected")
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

var sysStateEnum = map[uint16]string{
	0: "Waiting",
	1: "Checking",
	2: "On-Grid",
	3: "Emergency Power Supply",
	4: "Recoverable Fault",
	5: "Permanent Fault",
	6: "Self-Charging",
}

var workModeEnum = map[uint16]string{
	0: "Self-Use",
	1: "Time of Use",
	2: "Timing",
	3: "Passive",
	4: "Peak Shaving",
}

var workModeOptions = []string{"Self-Use", "Time of Use", "Timing", "Passive", "Peak Shaving"}

func regsHYD() []modbusmap.RegisterDef {
	return []modbusmap.RegisterDef{
		// System & Inverter (0x0404..0x048D)
		{Entity: model.Entity{ID: "inverter_state", Name: "System State", Component: model.ComponentSensor, Icon: "mdi:solar-power"}, Address: 0x0404, ValType: modbusmap.Enum, EnumMap: sysStateEnum},
		{Entity: model.Entity{ID: "inverter_temperature", Name: "Inverter Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(0)}, Address: 0x0418, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(2)}, Address: 0x0484, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "inverter_power", Name: "Active Output Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 0x0485, ValType: modbusmap.Int16, Scale: 10},
		{Entity: model.Entity{ID: "grid_voltage_l1", Name: "Grid Voltage L1", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 0x048D, ValType: modbusmap.Uint16, Scale: 0.1},

		// PV Strings (0x0584..0x0589)
		{Entity: model.Entity{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 0x0584, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)}, Address: 0x0585, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 0x0586, ValType: modbusmap.Uint16, Scale: 10},
		{Entity: model.Entity{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 0x0587, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "pv2_current", Name: "PV2 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)}, Address: 0x0588, ValType: modbusmap.Uint16, Scale: 0.01},
		{Entity: model.Entity{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 0x0589, ValType: modbusmap.Uint16, Scale: 10},

		// Battery (0x0604..0x0609)
		{Entity: model.Entity{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)}, Address: 0x0604, ValType: modbusmap.Uint16, Scale: 0.1},
		{Entity: model.Entity{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(2)}, Address: 0x0605, ValType: modbusmap.Int16, Scale: 0.01},
		{Entity: model.Entity{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)}, Address: 0x0606, ValType: modbusmap.Int16, Scale: 10},
		{Entity: model.Entity{ID: "battery_temperature", Name: "Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: model.IntPtr(0)}, Address: 0x0607, ValType: modbusmap.Int16},
		{Entity: model.Entity{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)}, Address: 0x0608, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "battery_soh", Name: "Battery SOH", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", EntityCategory: "diagnostic", Precision: model.IntPtr(0)}, Address: 0x0609, ValType: modbusmap.Uint16},

		// Energy totals (0x0684..0x069B)
		{Entity: model.Entity{ID: "day_pv_energy", Name: "Daily PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(2)}, Address: 0x0684, ValType: modbusmap.Uint32BE, Scale: 0.01},
		{Entity: model.Entity{ID: "total_pv_energy", Name: "Total PV Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(1)}, Address: 0x0686, ValType: modbusmap.Uint32BE, Scale: 0.1},
		{Entity: model.Entity{ID: "day_battery_charge", Name: "Daily Battery Charge", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(2)}, Address: 0x0696, ValType: modbusmap.Uint32BE, Scale: 0.01},
		{Entity: model.Entity{ID: "day_battery_discharge", Name: "Daily Battery Discharge", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: model.IntPtr(2)}, Address: 0x069A, ValType: modbusmap.Uint32BE, Scale: 0.01},

		// Writable settings (G3 Modbus)
		{Entity: model.Entity{ID: "export_limit_enabled", Name: "Export Limit Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Enable grid export power limiting (reg 0x1023)."}, Address: 0x1023, ValType: modbusmap.Bool},
		{Entity: model.Entity{ID: "export_limit_power", Name: "Export Limit Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Maximum allowed grid export power (reg 0x1024).", Min: 0, Max: 20000, Step: 100, Precision: model.IntPtr(0)}, Address: 0x1024, ValType: modbusmap.Uint16, Scale: 10},
		{Entity: model.Entity{ID: "battery_min_soc", Name: "On-Grid Min Battery SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Minimum battery SOC while grid-connected (reg 0x104D).", Min: 10, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 0x104D, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "battery_min_soc_eps", Name: "Off-Grid (EPS) Min Battery SOC", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Minimum battery SOC in backup/EPS mode (reg 0x104E).", Min: 5, Max: 100, Step: 1, Precision: model.IntPtr(0)}, Address: 0x104E, ValType: modbusmap.Uint16},
		{Entity: model.Entity{ID: "work_mode", Name: "Energy Storage Work Mode", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Inverter storage dispatch strategy (reg 0x1110).", Options: workModeOptions}, Address: 0x1110, ValType: modbusmap.Enum, EnumMap: workModeEnum},
	}
}

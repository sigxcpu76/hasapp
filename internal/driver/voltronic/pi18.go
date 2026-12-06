package voltronic

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
)

func init() {
	driver.Register(metaPI18, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return &PI18Driver{cfg: cfg}, nil
	})
}

var metaPI18 = driver.Metadata{
	ID:           "voltronic_pi18",
	Name:         "Voltronic / InfiniSolar V / Axpert (PI18)",
	Manufacturer: "Voltronic Power",
	Category:     model.CategoryInverter,
	Description:  "InfiniSolar V, Axpert King/VM III, and MPP Solar inverters using the PI18 protocol over RS232/USB-Serial or USB-HID.",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnHIDRaw,
	},
	DefaultBaud: 2400,
}

var pi18ModeMap = map[string]string{
	"00": "Power On",
	"01": "Standby",
	"02": "Bypass",
	"03": "Battery",
	"04": "Fault",
	"05": "Hybrid",
	"06": "Charge",
}

var pi18OutPrioOptions = []string{"Solar Utility Battery", "Solar Battery Utility"}
var pi18ChgPrioOptions = []string{"Solar First", "Solar + Utility", "Only Solar"}

// PI18Driver communicates with Voltronic PI18 inverters.
type PI18Driver struct {
	cfg model.DeviceConfig
	tr  Transport
}

func (d *PI18Driver) Metadata() driver.Metadata { return metaPI18 }

func (d *PI18Driver) Entities() []model.Entity {
	return []model.Entity{
		{ID: "inverter_mode", Name: "Inverter Mode", Component: model.ComponentSensor, Icon: "mdi:solar-power"},
		{ID: "grid_voltage", Name: "Grid Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(1)},
		{ID: "ac_output_voltage", Name: "AC Output Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "ac_output_frequency", Name: "AC Output Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(1)},
		{ID: "ac_output_apparent_power", Name: "AC Output Apparent Power", Component: model.ComponentSensor, DeviceClass: "apparent_power", StateClass: "measurement", Unit: "VA", Precision: model.IntPtr(0)},
		{ID: "load_power", Name: "Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},
		{ID: "load_percent", Name: "Load Percentage", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)},
		{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)},
		{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},
		{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)},
		{ID: "inverter_temperature", Name: "Heatsink Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},
		{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},
		{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},

		// Writable settings
		{ID: "output_source_priority", Name: "Output Source Priority", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Order of power sources for AC loads (POP).", Options: pi18OutPrioOptions},
		{ID: "charger_source_priority", Name: "Charger Source Priority", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Allowed battery charging sources (PCP).", Options: pi18ChgPrioOptions},
		{ID: "max_charge_current", Name: "Max Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Total combined solar + utility charge current (MCHGC).", Min: 10, Max: 120, Step: 10, Precision: model.IntPtr(0)},
		{ID: "max_ac_charge_current", Name: "Max AC Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Utility AC charger current limit (MUCHGC).", Min: 2, Max: 80, Step: 10, Precision: model.IntPtr(0)},
	}
}

func (d *PI18Driver) query(ctx context.Context, cmd string) (string, error) {
	raw, err := d.tr.Transact(ctx, EncodePI18('P', cmd))
	if err != nil {
		return "", err
	}
	return DecodePI18(raw)
}

func (d *PI18Driver) set(ctx context.Context, cmd string) error {
	raw, err := d.tr.Transact(ctx, EncodePI18('S', cmd))
	if err != nil {
		return err
	}
	_, err = DecodePI18(raw)
	return err
}

func (d *PI18Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.tr == nil {
		tr, err := openTransport(d.cfg.Connection, metaPI18.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.tr = tr
	}
	sn, err := d.query(ctx, "ID")
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("pi18 ID: %w", err)
	}
	// PI18 ID starts with 2-digit length prefix (e.g. "1492931904100552").
	if len(sn) > 2 {
		if n, err := strconv.Atoi(sn[:2]); err == nil && 2+n <= len(sn) {
			sn = sn[2 : 2+n]
		}
	}
	fw, _ := d.query(ctx, "VFW")
	return model.DeviceInfo{
		Manufacturer:    metaPI18.Manufacturer,
		Model:           metaPI18.Name,
		SerialNumber:    strings.TrimSpace(sn),
		FirmwareVersion: strings.TrimSpace(fw),
	}, nil
}

func (d *PI18Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.tr == nil {
		return model.Reading{}, fmt.Errorf("pi18: not connected")
	}
	vals := make(map[string]any)

	gs, err := d.query(ctx, "GS")
	if err != nil {
		return model.Reading{}, fmt.Errorf("pi18 GS: %w", err)
	}
	parsePI18GS(gs, vals)

	if mod, err := d.query(ctx, "MOD"); err == nil {
		m := strings.TrimSpace(mod)
		if label, ok := pi18ModeMap[m]; ok {
			vals["inverter_mode"] = label
		} else {
			vals["inverter_mode"] = m
		}
	}

	if piri, err := d.query(ctx, "PIRI"); err == nil {
		parsePI18PIRI(piri, vals)
	}

	return model.Reading{Timestamp: time.Now().UTC(), Values: vals}, nil
}

func parsePI18GS(payload string, vals map[string]any) {
	f := strings.Split(payload, ",")
	if len(f) < 19 {
		return
	}
	if v, ok := parseScaledFloat(f[0], 0.1, 1); ok {
		vals["grid_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[1], 0.1, 1); ok {
		vals["grid_frequency"] = v
	}
	if v, ok := parseScaledFloat(f[2], 0.1, 1); ok {
		vals["ac_output_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[3], 0.1, 1); ok {
		vals["ac_output_frequency"] = v
	}
	if v, ok := parseIntVal(f[4]); ok {
		vals["ac_output_apparent_power"] = v
	}
	if v, ok := parseIntVal(f[5]); ok {
		vals["load_power"] = v
	}
	if v, ok := parseIntVal(f[6]); ok {
		vals["load_percent"] = v
	}
	battV, hasBattV := parseScaledFloat(f[7], 0.1, 1)
	if hasBattV {
		vals["battery_voltage"] = battV
	}
	// f[8] = SCC1 batt V, f[9] = SCC2 batt V
	dischgA, _ := parseScaledFloat(f[10], 1, 1)
	chgA, _ := parseScaledFloat(f[11], 1, 1)
	netA := roundTo(chgA-dischgA, 1)
	vals["battery_current"] = netA
	if hasBattV {
		vals["battery_power"] = roundTo(battV*netA, 0)
	}
	if v, ok := parseIntVal(f[12]); ok {
		vals["battery_soc"] = v
	}
	if v, ok := parseIntVal(f[13]); ok {
		vals["inverter_temperature"] = v
	}
	// f[14] = MPPT1 temp, f[15] = MPPT2 temp
	if v, ok := parseIntVal(f[16]); ok {
		vals["pv1_power"] = v
	}
	if v, ok := parseIntVal(f[17]); ok {
		vals["pv2_power"] = v
	}
	if v, ok := parseScaledFloat(f[18], 0.1, 1); ok {
		vals["pv1_voltage"] = v
	}
	if len(f) > 19 {
		if v, ok := parseScaledFloat(f[19], 0.1, 1); ok {
			vals["pv2_voltage"] = v
		}
	}
}

func parsePI18PIRI(payload string, vals map[string]any) {
	f := strings.Split(payload, ",")
	if len(f) < 19 {
		return
	}
	if v, ok := parseIntVal(f[13]); ok {
		vals["max_ac_charge_current"] = v
	}
	if v, ok := parseIntVal(f[14]); ok {
		vals["max_charge_current"] = v
	}
	if idx, ok := parseIntVal(f[16]); ok && idx >= 0 && idx < len(pi18OutPrioOptions) {
		vals["output_source_priority"] = pi18OutPrioOptions[idx]
	}
	if idx, ok := parseIntVal(f[17]); ok && idx >= 0 && idx < len(pi18ChgPrioOptions) {
		vals["charger_source_priority"] = pi18ChgPrioOptions[idx]
	}
}

func (d *PI18Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.tr == nil {
		return fmt.Errorf("pi18: not connected")
	}
	switch entityID {
	case "output_source_priority":
		idx := indexIgnoreCase(pi18OutPrioOptions, fmt.Sprint(value))
		if idx < 0 {
			return fmt.Errorf("invalid output_source_priority %q", value)
		}
		return d.set(ctx, fmt.Sprintf("POP%d", idx))
	case "charger_source_priority":
		idx := indexIgnoreCase(pi18ChgPrioOptions, fmt.Sprint(value))
		if idx < 0 {
			return fmt.Errorf("invalid charger_source_priority %q", value)
		}
		return d.set(ctx, fmt.Sprintf("PCP0,%d", idx))
	case "max_charge_current":
		v, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
		if err != nil || v < 10 || v > 120 {
			return fmt.Errorf("invalid max_charge_current %v", value)
		}
		return d.set(ctx, fmt.Sprintf("MCHGC0,%03d", v))
	case "max_ac_charge_current":
		v, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
		if err != nil || v < 2 || v > 80 {
			return fmt.Errorf("invalid max_ac_charge_current %v", value)
		}
		return d.set(ctx, fmt.Sprintf("MUCHGC0,%03d", v))
	default:
		return fmt.Errorf("pi18: entity %q is not writable", entityID)
	}
}

func (d *PI18Driver) Close() error {
	if d.tr != nil {
		err := d.tr.Close()
		d.tr = nil
		return err
	}
	return nil
}

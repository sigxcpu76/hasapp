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
	driver.Register(metaPI30, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return &PI30Driver{cfg: cfg}, nil
	})
}

var metaPI30 = driver.Metadata{
	ID:           "voltronic_pi30",
	Name:         "Voltronic / Axpert / MPP Solar (PI30)",
	Manufacturer: "Voltronic Power",
	Category:     model.CategoryInverter,
	Description:  "Axpert, PIP-MS/MK/MAX, and MPP Solar inverters using the PI30 protocol over RS232/USB-Serial or USB-HID.",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnHIDRaw,
	},
	DefaultBaud: 2400,
}

var pi30ModeMap = map[string]string{
	"P": "Power On",
	"S": "Standby",
	"L": "Line",
	"B": "Battery",
	"F": "Fault",
	"H": "Power Saving",
	"D": "Shutdown",
}

var pi30OutPrioOptions = []string{"Utility First", "Solar First", "SBU"}
var pi30ChgPrioOptions = []string{"Utility First", "Solar First", "Solar + Utility", "Only Solar"}

// PI30Driver communicates with Voltronic PI30 inverters.
type PI30Driver struct {
	cfg model.DeviceConfig
	tr  Transport
}

func (d *PI30Driver) Metadata() driver.Metadata { return metaPI30 }

func (d *PI30Driver) Entities() []model.Entity {
	return []model.Entity{
		{ID: "inverter_mode", Name: "Inverter Mode", Component: model.ComponentSensor, Icon: "mdi:solar-power"},
		{ID: "grid_voltage", Name: "Grid Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(1)},
		{ID: "ac_output_voltage", Name: "AC Output Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "ac_output_frequency", Name: "AC Output Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: model.IntPtr(1)},
		{ID: "ac_output_apparent_power", Name: "AC Output Apparent Power", Component: model.ComponentSensor, DeviceClass: "apparent_power", StateClass: "measurement", Unit: "VA", Precision: model.IntPtr(0)},
		{ID: "load_power", Name: "Load Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},
		{ID: "load_percent", Name: "Load Percentage", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)},
		{ID: "bus_voltage", Name: "DC Bus Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(2)},
		{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)},
		{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},
		{ID: "battery_soc", Name: "Battery SOC", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: model.IntPtr(0)},
		{ID: "inverter_temperature", Name: "Inverter Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: model.IntPtr(0)},
		{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: model.IntPtr(1)},
		{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: model.IntPtr(1)},
		{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: model.IntPtr(0)},

		// Writable settings
		{ID: "output_source_priority", Name: "Output Source Priority", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Order of power sources used to supply AC loads (POP).", Options: pi30OutPrioOptions},
		{ID: "charger_source_priority", Name: "Charger Source Priority", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Allowed sources for battery charging (PCP).", Options: pi30ChgPrioOptions},
		{ID: "max_charge_current", Name: "Max Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Total combined solar + utility charge current (MNCHGC).", Min: 10, Max: 120, Step: 10, Precision: model.IntPtr(0)},
		{ID: "max_ac_charge_current", Name: "Max AC Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Utility AC charger current limit (MUCHGC).", Min: 2, Max: 80, Step: 10, Precision: model.IntPtr(0)},
		{ID: "bulk_charge_voltage", Name: "Bulk Charge Voltage (C.V.)", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Constant-voltage absorption charge target (PCVV).", Min: 48.0, Max: 58.4, Step: 0.1, Precision: model.IntPtr(1)},
		{ID: "float_charge_voltage", Name: "Float Charge Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maintenance float charging voltage (PBFT).", Min: 48.0, Max: 58.4, Step: 0.1, Precision: model.IntPtr(1)},
		{ID: "back_to_grid_voltage", Name: "Back to Grid Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery voltage to switch from battery back to utility in SBU mode (PBCV).", Min: 44.0, Max: 51.0, Step: 0.5, Precision: model.IntPtr(1)},
		{ID: "back_to_discharge_voltage", Name: "Back to Discharge Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery voltage to return to battery mode in SBU mode (PBDV).", Min: 48.0, Max: 58.0, Step: 0.5, Precision: model.IntPtr(1)},
		{ID: "battery_cutoff_voltage", Name: "Low DC Cut-off Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Low battery shutdown voltage threshold (PSDV).", Min: 40.0, Max: 48.0, Step: 0.1, Precision: model.IntPtr(1)},
	}
}

func (d *PI30Driver) query(ctx context.Context, cmd string) (string, error) {
	raw, err := d.tr.Transact(ctx, EncodePI30(cmd))
	if err != nil {
		return "", err
	}
	return DecodePI30(raw)
}

func (d *PI30Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.tr == nil {
		tr, err := openTransport(d.cfg.Connection, metaPI30.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.tr = tr
	}
	sn, err := d.query(ctx, "QID")
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("pi30 QID: %w", err)
	}
	fw, _ := d.query(ctx, "QVFW")
	fw = strings.TrimPrefix(fw, "VERFW:")
	return model.DeviceInfo{
		Manufacturer:    metaPI30.Manufacturer,
		Model:           metaPI30.Name,
		SerialNumber:    strings.TrimSpace(sn),
		FirmwareVersion: strings.TrimSpace(fw),
	}, nil
}

func (d *PI30Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.tr == nil {
		return model.Reading{}, fmt.Errorf("pi30: not connected")
	}
	vals := make(map[string]any)

	qpigs, err := d.query(ctx, "QPIGS")
	if err != nil {
		return model.Reading{}, fmt.Errorf("pi30 QPIGS: %w", err)
	}
	parsePI30QPIGS(qpigs, vals)

	if qmod, err := d.query(ctx, "QMOD"); err == nil {
		if label, ok := pi30ModeMap[strings.TrimSpace(qmod)]; ok {
			vals["inverter_mode"] = label
		} else {
			vals["inverter_mode"] = strings.TrimSpace(qmod)
		}
	}

	if qpiri, err := d.query(ctx, "QPIRI"); err == nil {
		parsePI30QPIRI(qpiri, vals)
	}

	return model.Reading{Timestamp: time.Now().UTC(), Values: vals}, nil
}

func parsePI30QPIGS(payload string, vals map[string]any) {
	f := strings.Fields(payload)
	if len(f) < 16 {
		return
	}
	if v, ok := parseScaledFloat(f[0], 1, 1); ok {
		vals["grid_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[1], 1, 1); ok {
		vals["grid_frequency"] = v
	}
	if v, ok := parseScaledFloat(f[2], 1, 1); ok {
		vals["ac_output_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[3], 1, 1); ok {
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
	if v, ok := parseIntVal(f[7]); ok {
		vals["bus_voltage"] = v
	}
	battV, hasBattV := parseScaledFloat(f[8], 1, 2)
	if hasBattV {
		vals["battery_voltage"] = battV
	}
	chgA, _ := parseScaledFloat(f[9], 1, 1)
	if v, ok := parseIntVal(f[10]); ok {
		vals["battery_soc"] = v
	}
	if v, ok := parseIntVal(f[11]); ok {
		vals["inverter_temperature"] = v
	}
	pvA, hasPVA := parseScaledFloat(f[12], 1, 1)
	if hasPVA {
		vals["pv1_current"] = pvA
	}
	pvV, hasPVV := parseScaledFloat(f[13], 1, 1)
	if hasPVV {
		vals["pv1_voltage"] = pvV
	}
	dischgA, _ := parseScaledFloat(f[15], 1, 1)

	netA := roundTo(chgA-dischgA, 1)
	vals["battery_current"] = netA
	if hasBattV {
		vals["battery_power"] = roundTo(battV*netA, 0)
	}

	// Field 19 (0-indexed) is PV1 charging power in W on newer PI30 firmware; fallback to V*A.
	if len(f) >= 20 {
		if pw, ok := parseIntVal(f[19]); ok {
			vals["pv1_power"] = pw
			return
		}
	}
	if hasPVV && hasPVA {
		vals["pv1_power"] = roundTo(pvV*pvA, 0)
	}
}

func parsePI30QPIRI(payload string, vals map[string]any) {
	f := strings.Fields(payload)
	if len(f) < 18 {
		return
	}
	if v, ok := parseScaledFloat(f[8], 1, 1); ok {
		vals["back_to_grid_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[9], 1, 1); ok {
		vals["battery_cutoff_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[10], 1, 1); ok {
		vals["bulk_charge_voltage"] = v
	}
	if v, ok := parseScaledFloat(f[11], 1, 1); ok {
		vals["float_charge_voltage"] = v
	}
	if v, ok := parseIntVal(f[13]); ok {
		vals["max_ac_charge_current"] = v
	}
	if v, ok := parseIntVal(f[14]); ok {
		vals["max_charge_current"] = v
	}
	if idx, ok := parseIntVal(f[16]); ok && idx >= 0 && idx < len(pi30OutPrioOptions) {
		vals["output_source_priority"] = pi30OutPrioOptions[idx]
	}
	if idx, ok := parseIntVal(f[17]); ok && idx >= 0 && idx < len(pi30ChgPrioOptions) {
		vals["charger_source_priority"] = pi30ChgPrioOptions[idx]
	}
	if len(f) > 22 {
		if v, ok := parseScaledFloat(f[22], 1, 1); ok {
			vals["back_to_discharge_voltage"] = v
		}
	}
}

func (d *PI30Driver) Write(ctx context.Context, entityID string, value any) error {
	if d.tr == nil {
		return fmt.Errorf("pi30: not connected")
	}
	var cmd string
	switch entityID {
	case "output_source_priority":
		idx := indexIgnoreCase(pi30OutPrioOptions, fmt.Sprint(value))
		if idx < 0 {
			return fmt.Errorf("invalid output_source_priority %q", value)
		}
		cmd = fmt.Sprintf("POP%02d", idx)
	case "charger_source_priority":
		idx := indexIgnoreCase(pi30ChgPrioOptions, fmt.Sprint(value))
		if idx < 0 {
			return fmt.Errorf("invalid charger_source_priority %q", value)
		}
		cmd = fmt.Sprintf("PCP%02d", idx)
	case "max_charge_current":
		v, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
		if err != nil || v < 10 || v > 120 {
			return fmt.Errorf("invalid max_charge_current %v", value)
		}
		cmd = fmt.Sprintf("MNCHGC%03d", v)
	case "max_ac_charge_current":
		v, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(value)))
		if err != nil || v < 2 || v > 80 {
			return fmt.Errorf("invalid max_ac_charge_current %v", value)
		}
		cmd = fmt.Sprintf("MUCHGC%03d", v)
	case "bulk_charge_voltage":
		v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(value)), 64)
		if err != nil || v < 48.0 || v > 58.4 {
			return fmt.Errorf("invalid bulk_charge_voltage %v", value)
		}
		cmd = fmt.Sprintf("PCVV%04.1f", v)
	case "float_charge_voltage":
		v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(value)), 64)
		if err != nil || v < 48.0 || v > 58.4 {
			return fmt.Errorf("invalid float_charge_voltage %v", value)
		}
		cmd = fmt.Sprintf("PBFT%04.1f", v)
	case "back_to_grid_voltage":
		v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(value)), 64)
		if err != nil || v < 44.0 || v > 51.0 {
			return fmt.Errorf("invalid back_to_grid_voltage %v", value)
		}
		cmd = fmt.Sprintf("PBCV%04.1f", v)
	case "back_to_discharge_voltage":
		v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(value)), 64)
		if err != nil || v < 48.0 || v > 58.0 {
			return fmt.Errorf("invalid back_to_discharge_voltage %v", value)
		}
		cmd = fmt.Sprintf("PBDV%04.1f", v)
	case "battery_cutoff_voltage":
		v, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(value)), 64)
		if err != nil || v < 40.0 || v > 48.0 {
			return fmt.Errorf("invalid battery_cutoff_voltage %v", value)
		}
		cmd = fmt.Sprintf("PSDV%04.1f", v)
	default:
		return fmt.Errorf("pi30: entity %q is not writable", entityID)
	}

	resp, err := d.query(ctx, cmd)
	if err != nil {
		return err
	}
	if resp != "ACK" {
		return fmt.Errorf("pi30: unexpected response %q to %s", resp, cmd)
	}
	return nil
}

func (d *PI30Driver) Close() error {
	if d.tr != nil {
		err := d.tr.Close()
		d.tr = nil
		return err
	}
	return nil
}

func indexIgnoreCase(opts []string, s string) int {
	s = strings.TrimSpace(s)
	for i, o := range opts {
		if strings.EqualFold(o, s) {
			return i
		}
	}
	return -1
}

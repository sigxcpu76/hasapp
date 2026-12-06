package pi17

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
	"github.com/sigxcpu/hasapp/internal/transport/stream"
)

func init() {
	driver.Register(meta, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return &Driver{
			cfg:    cfg,
			logger: slog.Default().With("driver", meta.ID, "device", cfg.ID),
			values: make(map[string]any),
		}, nil
	})
}

var meta = driver.Metadata{
	ID:           "voltronic_pi17",
	Name:         "Voltronic / MPP Solar MPI Hybrid (PI17 Full)",
	Manufacturer: "Voltronic / MPP Solar",
	Category:     model.CategoryInverter,
	Description:  "Full PI17/SEC protocol for MPP Solar MPI 10kW / InfiniSolar hybrids over RS232 or Serial-over-TCP: per-phase R/S/T telemetry, 22 warning binary sensors, tiered polling, all documented sibling-preserving settings, energy counters, raw command passthrough, and optional SolarPower socat proxy.",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnTCP,
	},
	DefaultBaud: 2400,
}

var sepOptions = []string{"Battery-Load-Grid", "Load-Battery-Grid", "Load-Grid-Battery"}
var battTypeOptions = []string{"Ordinary", "Li-Fe"}
var battChargeSourceOptions = []string{"PV and Grid", "PV Only", "None"}
var loadSupplyPVAvailOptions = []string{"PV - Battery - Grid", "PV - Grid - Battery"}
var loadSupplyPVUnavailOptions = []string{"Battery - Grid", "Grid - Battery"}
var acOutVoltageOptions = []string{"202V", "208V", "220V", "230V", "240V"}
var acOutFreqOptions = []string{"50Hz", "60Hz"}
var machineModelOptions = []string{
	"050 - Hybrid (VDE)",
	"051 - Hybrid (AS4777)",
	"054 - Hybrid (G83)",
	"058 - Hybrid (VDE4105)",
	"100 - Grid-Tie (VDE)",
	"108 - Grid-Tie (VDE4105)",
	"150 - Off-Grid (I)",
	"151 - Off-Grid (III)",
}
var lcdSleepMap = map[string]int{
	"Always On": 0,
	"1 min":     1,
	"2 min":     2,
	"10 min":    10,
	"20 min":    20,
}
var lcdSleepOptions = []string{"Always On", "1 min", "2 min", "10 min", "20 min"}

// Driver wraps the full PI17 Client with tiered polling, raw passthrough, and optional socat proxy.
type Driver struct {
	cfg    model.DeviceConfig
	logger *slog.Logger

	port        stream.Port
	portLock    *sync.Mutex
	client      *Client
	socat       *stream.SocatProxy
	socatCancel context.CancelFunc

	lastSettingsPoll time.Time
	lastEnergyPoll   time.Time
	forceSettings    bool

	// Cached compound settings for sibling-preserving updates (MCHGV, BATDV, BCA, ACCB, AAPF).
	lastBattSettings *BatterySettings
	lastAutoPF       *AutoAdjustPF
	values           map[string]any
}

var _ driver.RawCommander = (*Driver)(nil)

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	p0, p1, p2 := model.IntPtr(0), model.IntPtr(1), model.IntPtr(2)
	list := []model.Entity{
		// Solar / PV
		{ID: "pv1_voltage", Name: "PV1 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p1},
		{ID: "pv2_voltage", Name: "PV2 Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p1},
		{ID: "pv1_current", Name: "PV1 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: p2},
		{ID: "pv2_current", Name: "PV2 Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: p2},
		{ID: "pv1_power", Name: "PV1 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "pv2_power", Name: "PV2 Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "pv_total_power", Name: "PV Total Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "solar_input_1_working", Name: "Solar Input 1 Working", Component: model.ComponentBinarySensor, DeviceClass: "running"},
		{ID: "solar_input_2_working", Name: "Solar Input 2 Working", Component: model.ComponentBinarySensor, DeviceClass: "running"},

		// Battery
		{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p1},
		{ID: "battery_soc", Name: "Battery Capacity", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: p0},
		{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: p1},
		{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "battery_direction", Name: "Battery Power Direction", Component: model.ComponentSensor, Icon: "mdi:swap-horizontal"},

		// Grid Totals + Frequency
		{ID: "grid_frequency", Name: "Grid Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: p2},
		{ID: "grid_power", Name: "Grid Active Power Total", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "grid_import_power", Name: "Grid Import Power Total", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "grid_export_power", Name: "Grid Export Power Total", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},

		// AC Output Totals + Frequency
		{ID: "ac_output_frequency", Name: "AC Output Frequency", Component: model.ComponentSensor, DeviceClass: "frequency", StateClass: "measurement", Unit: "Hz", Precision: p2},
		{ID: "load_power", Name: "AC Output Active Power Total", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "ac_output_apparent_power", Name: "AC Output Apparent Power Total", Component: model.ComponentSensor, DeviceClass: "apparent_power", StateClass: "measurement", Unit: "VA", Precision: p0},
		{ID: "load_percent", Name: "Output Load", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", Precision: p0},
		{ID: "ac_output_connected", Name: "AC Output Connected", Component: model.ComponentBinarySensor, DeviceClass: "connectivity"},
		{ID: "dc_ac_power_direction", Name: "DC/AC Power Direction", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
		{ID: "line_power_direction", Name: "Line Power Direction", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
	}

	// Per-phase R/S/T Grid & Output sensors
	for _, ph := range []string{"r", "s", "t"} {
		PH := strings.ToUpper(ph)
		list = append(list,
			model.Entity{ID: "grid_voltage_" + ph, Name: "Grid Voltage " + PH, Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p1},
			model.Entity{ID: "grid_current_" + ph, Name: "Grid Current " + PH, Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", EntityCategory: "diagnostic", Precision: p1},
			model.Entity{ID: "grid_power_" + ph, Name: "Grid Active Power " + PH, Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
			model.Entity{ID: "grid_import_power_" + ph, Name: "Grid Import Power " + PH, Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", EntityCategory: "diagnostic", Precision: p0},
			model.Entity{ID: "grid_export_power_" + ph, Name: "Grid Export Power " + PH, Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", EntityCategory: "diagnostic", Precision: p0},
			model.Entity{ID: "ac_output_voltage_" + ph, Name: "AC Output Voltage " + PH, Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p1},
			model.Entity{ID: "ac_output_current_" + ph, Name: "AC Output Current " + PH, Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", EntityCategory: "diagnostic", Precision: p1},
			model.Entity{ID: "load_power_" + ph, Name: "AC Output Active Power " + PH, Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
			model.Entity{ID: "ac_output_apparent_power_" + ph, Name: "AC Output Apparent Power " + PH, Component: model.ComponentSensor, DeviceClass: "apparent_power", StateClass: "measurement", Unit: "VA", EntityCategory: "diagnostic", Precision: p0},
		)
	}

	// Temperatures, Status, Faults, Energy
	list = append(list,
		model.Entity{ID: "inverter_mode", Name: "Inverter Mode", Component: model.ComponentSensor, Icon: "mdi:solar-power"},
		model.Entity{ID: "inverter_temperature", Name: "Inner Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: p0},
		model.Entity{ID: "component_temperature", Name: "Component Max Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: p0},
		model.Entity{ID: "battery_temperature", Name: "External Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p0},
		model.Entity{ID: "fault_code", Name: "Fault Code", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: p0},
		model.Entity{ID: "fault_description", Name: "Fault Description", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
		model.Entity{ID: "has_warning", Name: "Active Warning", Component: model.ComponentBinarySensor, DeviceClass: "problem", EntityCategory: "diagnostic"},
		model.Entity{ID: "warning_summary", Name: "Warning Summary", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
		model.Entity{ID: "day_pv_energy", Name: "Daily Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: p2},
		model.Entity{ID: "month_pv_energy", Name: "Monthly Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: p1},
		model.Entity{ID: "year_pv_energy", Name: "Yearly Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: p1},
		model.Entity{ID: "total_pv_energy", Name: "Total Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: p0},
	)

	// All 22 individual PI17 warning binary sensors
	for _, w := range warningDefs {
		list = append(list, model.Entity{
			ID:             w.id,
			Name:           "Warning: " + w.name,
			Component:      model.ComponentBinarySensor,
			DeviceClass:    "problem",
			EntityCategory: "diagnostic",
		})
	}

	// === Writable Settings: MyPower Management (SolarPower) ===
	list = append(list,
		model.Entity{ID: "machine_model", Name: "Operation Mode / Machine Model", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Grid-tie with backup (Hybrid), Grid-Tie, or Off-Grid mode (DM).", Options: machineModelOptions, RequiresConfirm: true},
		model.Entity{ID: "solar_energy_priority", Name: "PV Energy Supply Priority", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Priority order for PV generation (SEP: Backup I / II / III).", Options: sepOptions},
		model.Entity{ID: "battery_charging_source", Name: "Battery Charging Source", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Allowed battery charging sources (EDA + EDB).", Options: battChargeSourceOptions},
		model.Entity{ID: "load_supply_pv_available", Name: "Load Supply Source (PV Available)", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Priority order to power loads when PV is present (EDD).", Options: loadSupplyPVAvailOptions},
		model.Entity{ID: "load_supply_pv_unavailable", Name: "Load Supply Source (PV Unavailable)", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Priority order to power loads when PV is absent (EDE).", Options: loadSupplyPVUnavailOptions},
		model.Entity{ID: "allow_feed_to_grid", Name: "Allow Feed-In to Grid", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Allow feeding surplus PV generation to grid (EDC)."},
		model.Entity{ID: "allow_battery_feed_solar_normal", Name: "Allow Battery Feed to Grid (PV Available)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Allow discharging battery into grid when PV is available (EDF)."},
		model.Entity{ID: "allow_battery_feed_solar_loss", Name: "Allow Battery Feed to Grid (PV Unavailable)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "MyPower Management", Description: "Allow discharging battery into grid when PV is absent (EDG)."},
		model.Entity{ID: "allow_solar_charge_battery", Name: "Allow Solar Charge Battery (EDA)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Granular EDA flag: allow PV to charge battery."},
		model.Entity{ID: "allow_ac_charge_battery", Name: "Allow AC Charge Battery (EDB)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Granular EDB flag: allow AC grid to charge battery."},
		model.Entity{ID: "allow_battery_discharge_solar_normal", Name: "Allow Battery Discharge to Load (PV Available, EDD)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Granular EDD flag: allow battery discharge to loads when PV is available."},
		model.Entity{ID: "allow_battery_discharge_solar_loss", Name: "Allow Battery Discharge to Load (PV Unavailable, EDE)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Granular EDE flag: allow battery discharge to loads when PV is absent."},
		model.Entity{ID: "ac_charge_time_bucket", Name: "AC Charge Time Window", Component: model.ComponentText, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Scheduled AC charging window HH:MM-HH:MM (ACCT).", Pattern: `^\d{2}:\d{2}-\d{2}:\d{2}$`},
		model.Entity{ID: "ac_load_time_bucket", Name: "AC Output Load Time Window", Component: model.ComponentText, EntityCategory: "config", Writable: true, Section: "Power Priorities", Description: "Scheduled AC output window HH:MM-HH:MM (ACLT).", Pattern: `^\d{2}:\d{2}-\d{2}:\d{2}$`},
		model.Entity{ID: "ac_output_rated_voltage", Name: "AC Output Rated Voltage", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Nominal inverter AC output voltage (Vnnnn).", Options: acOutVoltageOptions, RequiresConfirm: true},
		model.Entity{ID: "ac_output_rated_frequency", Name: "AC Output Rated Frequency", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Nominal inverter AC output frequency (F50/F60).", Options: acOutFreqOptions, RequiresConfirm: true},

		// === Writable Settings: Battery & Charging ===
		model.Entity{ID: "battery_type", Name: "Battery Type", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Battery chemistry profile (BT).", Options: battTypeOptions},
		model.Entity{ID: "max_charge_current", Name: "Max Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum total battery charge current (MCHGC).", Min: 5, Max: 200, Step: 0.5, Precision: p1},
		model.Entity{ID: "max_ac_charge_current", Name: "Max AC Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum AC grid charging current (MUCHGC).", Min: 0, Max: 200, Step: 0.5, Precision: p1},
		model.Entity{ID: "max_discharge_current_hybrid", Name: "Max Discharge Current (Hybrid)", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Maximum hybrid battery discharge current (BDCM).", Min: 10, Max: 300, Step: 1, Precision: p0},
		model.Entity{ID: "bulk_charge_voltage", Name: "Bulk Charge Voltage (C.V.)", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Constant-voltage absorption charge voltage (MCHGV).", Min: 48.0, Max: 62.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "float_charge_voltage", Name: "Float Charge Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Float maintenance charge voltage (MCHGV).", Min: 48.0, Max: 62.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "battery_under_voltage", Name: "Battery Under-Voltage Cutoff", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Low battery cutoff voltage (BATDV).", Min: 40.0, Max: 52.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "battery_under_back_voltage", Name: "Battery Under-Voltage Recovery", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Recovery voltage after under-voltage cutoff (BATDV).", Min: 42.0, Max: 56.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "battery_weak_voltage", Name: "Battery Weak Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Weak battery threshold while on-grid (BATDV).", Min: 42.0, Max: 54.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "battery_weak_back_voltage", Name: "Battery Weak Recovery Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Recovery voltage from weak battery state (BATDV).", Min: 44.0, Max: 58.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "float_stop_charge_current", Name: "Float Stop Charge Current", Component: model.ComponentNumber, DeviceClass: "current", Unit: "A", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Current threshold to transition to float (BCA).", Min: 0, Max: 100, Step: 0.5, Precision: p1},
		model.Entity{ID: "float_keep_charge_time", Name: "Float Keep Charge Time", Component: model.ComponentNumber, DeviceClass: "duration", Unit: "min", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Absorption hold time before float (BCA).", Min: 0, Max: 600, Step: 5, Precision: p0},
		model.Entity{ID: "float_resume_charge_voltage", Name: "Float Resume Charge Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Voltage to re-trigger bulk charge (BCA).", Min: 44.0, Max: 58.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "ac_charger_keep_battery_enabled", Name: "AC Charger Keep Battery", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Enable AC charger keep-battery voltage floor (ACCB)."},
		model.Entity{ID: "ac_charger_keep_battery_voltage", Name: "AC Charger Keep Battery Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Voltage floor for AC charger keep-battery (ACCB).", Min: 42.0, Max: 58.0, Step: 0.1, Precision: p1},
		model.Entity{ID: "battery_temp_compensation", Name: "Battery Temp Compensation", Component: model.ComponentNumber, Unit: "mV", EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Temperature voltage compensation per cell (BTS).", Min: 0, Max: 10, Step: 0.5, Precision: p1},
		model.Entity{ID: "battery_self_test", Name: "Battery Self-Test / Activation", Component: model.ComponentButton, EntityCategory: "config", Writable: true, Section: "Battery & Charging", Description: "Trigger Li-Fe battery charge activation (BST)."},

		// === Writable Settings: Grid & Export ===
		model.Entity{ID: "max_grid_feed_power", Name: "Max Grid Feed-In Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Maximum power fed into the grid (GPMP).", Min: 0, Max: 15000, Step: 100, Precision: p0},
		model.Entity{ID: "max_output_power", Name: "Max Output Power", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Maximum inverter AC output power (OPMP).", Min: 0, Max: 15000, Step: 100, Precision: p0},
		model.Entity{ID: "grid_high_voltage", Name: "Grid High Voltage Limit", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Upper AC grid voltage disconnect threshold (GOHV).", Min: 230.0, Max: 280.0, Step: 0.5, Precision: p1},
		model.Entity{ID: "grid_low_voltage", Name: "Grid Low Voltage Limit", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Lower AC grid voltage disconnect threshold (GOLV).", Min: 170.0, Max: 220.0, Step: 0.5, Precision: p1},
		model.Entity{ID: "grid_long_time_high_voltage", Name: "Grid Long-Time Avg High Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "10-minute average grid overvoltage limit (GLTHV).", Min: 230.0, Max: 270.0, Step: 0.5, Precision: p1},
		model.Entity{ID: "grid_high_frequency", Name: "Grid High Frequency Limit", Component: model.ComponentNumber, DeviceClass: "frequency", Unit: "Hz", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Upper AC grid frequency limit (GOHF).", Min: 50.2, Max: 65.0, Step: 0.1, Precision: p2},
		model.Entity{ID: "grid_low_frequency", Name: "Grid Low Frequency Limit", Component: model.ComponentNumber, DeviceClass: "frequency", Unit: "Hz", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Lower AC grid frequency limit (GOLF).", Min: 45.0, Max: 59.8, Step: 0.1, Precision: p2},
		model.Entity{ID: "feed_wait_time", Name: "Grid Feed Wait Time", Component: model.ComponentNumber, DeviceClass: "duration", Unit: "s", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Reconnect countdown before feeding grid (FT).", Min: 10, Max: 300, Step: 5, Precision: p0},
		model.Entity{ID: "feed_power_factor", Name: "Feed-In Power Factor", Component: model.ComponentNumber, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Power factor for grid export (-0.90 to +1.00, FPPF).", Min: -0.99, Max: 1.0, Step: 0.01, Precision: p2},
		model.Entity{ID: "auto_adjust_pf_enabled", Name: "Auto-Adjust PF (VDE4105)", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Enable automatic PF curve (AAPF)."},
		model.Entity{ID: "auto_adjust_pf_start_percent", Name: "Auto-Adjust PF Start %", Component: model.ComponentNumber, Unit: "%", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Output power % where PF curve begins (AAPF).", Min: 0, Max: 100, Step: 5, Precision: p0},
		model.Entity{ID: "auto_adjust_pf_min", Name: "Auto-Adjust PF Min", Component: model.ComponentNumber, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Minimum power factor on PF curve (AAPF).", Min: -0.99, Max: 1.0, Step: 0.01, Precision: p2},
		model.Entity{ID: "feed_power_cal_total", Name: "Feed Power Calibration Total", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Zero-export total calibration offset (FPADJ).", Min: -1000, Max: 1000, Step: 10, Precision: p0},
		model.Entity{ID: "feed_power_cal_r", Name: "Feed Power Calibration R", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Phase R calibration offset (FPRADJ).", Min: -1000, Max: 1000, Step: 10, Precision: p0},
		model.Entity{ID: "feed_power_cal_s", Name: "Feed Power Calibration S", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Phase S calibration offset (FPSADJ).", Min: -1000, Max: 1000, Step: 10, Precision: p0},
		model.Entity{ID: "feed_power_cal_t", Name: "Feed Power Calibration T", Component: model.ComponentNumber, DeviceClass: "power", Unit: "W", EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Phase T calibration offset (FPTADJ).", Min: -1000, Max: 1000, Step: 10, Precision: p0},
		model.Entity{ID: "allow_phase_loss", Name: "Allow Phase Loss", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "Grid & Export", Description: "Allow inverter operation during single phase loss (PLE)."},

		// === Writable Settings: PV & MPPT ===
		model.Entity{ID: "solar_high_voltage", Name: "Solar Input High Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "PV & MPPT", Description: "Maximum PV input voltage limit (SIHV).", Min: 500, Max: 950, Step: 5, Precision: p1},
		model.Entity{ID: "solar_low_voltage", Name: "Solar Input Low Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "PV & MPPT", Description: "Minimum PV start voltage (SILV).", Min: 150, Max: 500, Step: 5, Precision: p1},
		model.Entity{ID: "mppt_high_voltage", Name: "MPPT High Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "PV & MPPT", Description: "Upper MPPT tracking voltage (MPPTHV).", Min: 500, Max: 900, Step: 5, Precision: p1},
		model.Entity{ID: "mppt_low_voltage", Name: "MPPT Low Voltage", Component: model.ComponentNumber, DeviceClass: "voltage", Unit: "V", EntityCategory: "config", Writable: true, Section: "PV & MPPT", Description: "Lower MPPT tracking voltage (MPPTLV).", Min: 200, Max: 500, Step: 5, Precision: p1},

		// === Writable Settings: System & Flags ===
		model.Entity{ID: "load_output_enabled", Name: "AC Load Output Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Enable or disable inverter AC load output (LON).", RequiresConfirm: true},
		model.Entity{ID: "mute_buzzer", Name: "Mute Buzzer", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Silence inverter alarm buzzer (PEA/PDA)."},
		model.Entity{ID: "mute_buzzer_standby", Name: "Mute Buzzer in Standby", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Mute buzzer while in standby mode (PEB/PDB)."},
		model.Entity{ID: "mute_buzzer_bat_dischg", Name: "Mute Buzzer on Battery Discharge", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Mute buzzer only on battery discharge (PEC/PDC)."},
		model.Entity{ID: "generator_as_ac_input", Name: "Generator as AC Input", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Accept generator input on AC-in (PED/PDD)."},
		model.Entity{ID: "wide_ac_input_range", Name: "Wide AC Input Range", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Enable wide AC input voltage/frequency range (PEE/PDE)."},
		model.Entity{ID: "ng_relay_function", Name: "N-G Relay Function", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Enable Neutral-Ground bonding relay (PEF/PDF)."},
		model.Entity{ID: "parallel_output_enabled", Name: "Parallel Output Enabled", Component: model.ComponentSwitch, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Enable multi-inverter parallel AC output (PALE).", RequiresConfirm: true},
		model.Entity{ID: "lcd_sleep_time", Name: "LCD Sleep Timeout", Component: model.ComponentSelect, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Inverter LCD backlight timeout (LST).", Options: lcdSleepOptions},
		model.Entity{ID: "sync_clock", Name: "Sync Inverter Clock", Component: model.ComponentButton, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Set inverter RTC to current system time (DAT)."},
		model.Entity{ID: "restore_defaults", Name: "Restore Factory Defaults", Component: model.ComponentButton, EntityCategory: "config", Writable: true, Section: "System & Flags", Description: "Reset inverter parameters to factory defaults (PF).", RequiresConfirm: true},
	)

	return list
}

type warningDef struct {
	id   string
	name string
	get  func(*WarningStatus) bool
}

var warningDefs = []warningDef{
	{"warn_solar_input_1_loss", "Solar Input 1 Loss", func(w *WarningStatus) bool { return w.SolarInput1Loss }},
	{"warn_solar_input_2_loss", "Solar Input 2 Loss", func(w *WarningStatus) bool { return w.SolarInput2Loss }},
	{"warn_solar_input_1_high_v", "Solar Input 1 High Voltage", func(w *WarningStatus) bool { return w.SolarInput1VoltageTooHigh }},
	{"warn_solar_input_2_high_v", "Solar Input 2 High Voltage", func(w *WarningStatus) bool { return w.SolarInput2VoltageTooHigh }},
	{"warn_battery_under", "Battery Under Voltage", func(w *WarningStatus) bool { return w.BatteryUnder }},
	{"warn_battery_low", "Battery Low", func(w *WarningStatus) bool { return w.BatteryLow }},
	{"warn_battery_open", "Battery Disconnected", func(w *WarningStatus) bool { return w.BatteryOpen }},
	{"warn_battery_high_v", "Battery Voltage Too High", func(w *WarningStatus) bool { return w.BatteryVoltageTooHigh }},
	{"warn_battery_low_hybrid", "Battery Low in Hybrid Mode", func(w *WarningStatus) bool { return w.BatteryLowInHybridMode }},
	{"warn_grid_v_high_loss", "Grid Voltage High Loss", func(w *WarningStatus) bool { return w.GridVoltageHighLoss }},
	{"warn_grid_v_low_loss", "Grid Voltage Low Loss", func(w *WarningStatus) bool { return w.GridVoltageLowLoss }},
	{"warn_grid_f_high_loss", "Grid Frequency High Loss", func(w *WarningStatus) bool { return w.GridFrequencyHighLoss }},
	{"warn_grid_f_low_loss", "Grid Frequency Low Loss", func(w *WarningStatus) bool { return w.GridFrequencyLowLoss }},
	{"warn_ac_long_avg_over", "AC Long-Time Avg Over Voltage", func(w *WarningStatus) bool { return w.ACInputLongTimeAvgOver }},
	{"warn_ac_v_loss", "AC Input Voltage Loss", func(w *WarningStatus) bool { return w.ACInputVoltageLoss }},
	{"warn_ac_f_loss", "AC Input Frequency Loss", func(w *WarningStatus) bool { return w.ACInputFrequencyLoss }},
	{"warn_ac_island", "AC Input Island", func(w *WarningStatus) bool { return w.ACInputIsland }},
	{"warn_ac_phase_dislocation", "AC Phase Dislocation", func(w *WarningStatus) bool { return w.ACInputPhaseDislocation }},
	{"warn_over_temperature", "Over Temperature", func(w *WarningStatus) bool { return w.OverTemperature }},
	{"warn_overload", "Over Load", func(w *WarningStatus) bool { return w.OverLoad }},
	{"warn_epo_active", "EPO Active", func(w *WarningStatus) bool { return w.EPOActive }},
	{"warn_ac_wave_loss", "AC Input Wave Loss", func(w *WarningStatus) bool { return w.ACInputWaveLoss }},
}

func (d *Driver) RawCommand(_ context.Context, cmd string) (string, error) {
	if d.client == nil {
		return "", fmt.Errorf("pi17: not connected")
	}
	return d.client.RawCommand(cmd)
}

func (d *Driver) Connect(_ context.Context) (model.DeviceInfo, error) {
	if d.client == nil {
		port, err := stream.NewPort(d.cfg.Connection, meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		var lock *sync.Mutex
		if d.cfg.Connection.Type == model.ConnSerial {
			lock = serial.DefaultBusLocker.Lock(d.cfg.Connection.Address)
		} else {
			lock = &sync.Mutex{}
		}
		solarScale := 0.01
		if v, ok := d.cfg.Options["solar_current_scale"].(float64); ok && v > 0 {
			solarScale = v
		}
		d.port = port
		d.portLock = lock
		d.client = NewClient(port, lock, ClientOptions{
			Timeout:           d.cfg.Connection.Timeout(),
			Retries:           1,
			VerifyCRC:         true,
			SolarCurrentScale: solarScale,
			Logger:            d.logger,
		})

		if listen, ok := d.cfg.Options["socat_listen"].(string); ok && strings.TrimSpace(listen) != "" {
			sCtx, cancel := context.WithCancel(context.Background())
			d.socatCancel = cancel
			d.socat = stream.NewSocatProxy(strings.TrimSpace(listen), d.port, d.portLock, d.logger)
			go func() {
				if err := d.socat.Run(sCtx); err != nil {
					d.logger.Warn("socat proxy exited", "error", err)
				}
			}()
		}
	}

	sn, err := d.client.QuerySerialNumber()
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("pi17 ID: %w", err)
	}
	fw, _ := d.client.QueryFirmwareVersion()
	modelName := meta.Name
	if dm, err := d.client.QueryDeviceModel(); err == nil && dm.RatedVA > 0 {
		modelName = fmt.Sprintf("MPP Solar MPI %dVA (%dP)", dm.RatedVA, dm.ACOutputPhases)
	}
	d.forceSettings = true

	return model.DeviceInfo{
		Manufacturer:    meta.Manufacturer,
		Model:           modelName,
		SerialNumber:    sn,
		FirmwareVersion: fw,
	}, nil
}

func (d *Driver) Poll(_ context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("pi17: not connected")
	}
	if d.socat != nil && d.socat.Active() {
		return model.Reading{Timestamp: time.Now().UTC(), Values: cloneMap(d.values)}, nil
	}

	gs, err := d.client.QueryGeneralStatus()
	if err != nil {
		return model.Reading{}, fmt.Errorf("pi17 GS: %w", err)
	}
	d.values["pv1_voltage"] = roundTo(gs.SolarInputVoltage1, 1)
	d.values["pv2_voltage"] = roundTo(gs.SolarInputVoltage2, 1)
	d.values["pv1_current"] = roundTo(gs.SolarInputCurrent1, 2)
	d.values["pv2_current"] = roundTo(gs.SolarInputCurrent2, 2)
	d.values["battery_voltage"] = roundTo(gs.BatteryVoltage, 1)
	d.values["battery_soc"] = gs.BatteryCapacity
	d.values["battery_current"] = roundTo(gs.BatteryCurrent, 1)
	d.values["grid_voltage_r"] = roundTo(gs.ACInputVoltageR, 1)
	if gs.ACInputVoltageS != nil {
		d.values["grid_voltage_s"] = roundTo(*gs.ACInputVoltageS, 1)
	}
	if gs.ACInputVoltageT != nil {
		d.values["grid_voltage_t"] = roundTo(*gs.ACInputVoltageT, 1)
	}
	if gs.ACInputCurrentR != nil {
		d.values["grid_current_r"] = roundTo(*gs.ACInputCurrentR, 1)
	}
	if gs.ACInputCurrentS != nil {
		d.values["grid_current_s"] = roundTo(*gs.ACInputCurrentS, 1)
	}
	if gs.ACInputCurrentT != nil {
		d.values["grid_current_t"] = roundTo(*gs.ACInputCurrentT, 1)
	}
	d.values["grid_frequency"] = roundTo(gs.ACInputFrequency, 2)
	d.values["ac_output_voltage_r"] = roundTo(gs.ACOutputVoltageR, 1)
	if gs.ACOutputVoltageS != nil {
		d.values["ac_output_voltage_s"] = roundTo(*gs.ACOutputVoltageS, 1)
	}
	if gs.ACOutputVoltageT != nil {
		d.values["ac_output_voltage_t"] = roundTo(*gs.ACOutputVoltageT, 1)
	}
	if gs.ACOutputCurrentR != nil {
		d.values["ac_output_current_r"] = roundTo(*gs.ACOutputCurrentR, 1)
	}
	if gs.ACOutputCurrentS != nil {
		d.values["ac_output_current_s"] = roundTo(*gs.ACOutputCurrentS, 1)
	}
	if gs.ACOutputCurrentT != nil {
		d.values["ac_output_current_t"] = roundTo(*gs.ACOutputCurrentT, 1)
	}
	d.values["ac_output_frequency"] = roundTo(gs.ACOutputFrequency, 2)
	d.values["inverter_temperature"] = gs.InnerTemperature
	d.values["component_temperature"] = gs.ComponentMaxTemperature
	d.values["battery_temperature"] = gs.ExternalBatteryTemperature

	if ps, err := d.client.QueryPowerStatus(); err == nil {
		d.values["pv1_power"] = ps.SolarInputPower1
		d.values["pv2_power"] = ps.SolarInputPower2
		d.values["pv_total_power"] = ps.SolarInputPower1 + ps.SolarInputPower2
		d.values["solar_input_1_working"] = ps.SolarInput1Working
		d.values["solar_input_2_working"] = ps.SolarInput2Working

		var battW int
		if ps.BatteryPower != nil {
			battW = *ps.BatteryPower
		} else if gs.BatteryCurrent != 0 {
			battW = int(math.Round(gs.BatteryVoltage * gs.BatteryCurrent))
		}
		d.values["battery_power"] = battW
		d.values["battery_direction"] = ps.BatteryPowerDirection
		d.values["dc_ac_power_direction"] = ps.DCACPowerDirection
		d.values["line_power_direction"] = ps.LinePowerDirection
		d.values["ac_output_connected"] = ps.ACOutputConnected
		d.values["load_output_enabled"] = ps.ACOutputConnected

		setSplit := func(ph string, w int) {
			d.values["grid_power_"+ph] = w
			if w >= 0 {
				d.values["grid_import_power_"+ph] = w
				d.values["grid_export_power_"+ph] = 0
			} else {
				d.values["grid_import_power_"+ph] = 0
				d.values["grid_export_power_"+ph] = -w
			}
		}
		setSplit("r", ps.ACInputActivePowerR)
		setSplit("s", ps.ACInputActivePowerS)
		setSplit("t", ps.ACInputActivePowerT)

		d.values["grid_power"] = ps.ACInputTotalActivePower
		if ps.ACInputTotalActivePower >= 0 {
			d.values["grid_import_power"] = ps.ACInputTotalActivePower
			d.values["grid_export_power"] = 0
		} else {
			d.values["grid_import_power"] = 0
			d.values["grid_export_power"] = -ps.ACInputTotalActivePower
		}

		d.values["load_power_r"] = ps.ACOutputActivePowerR
		d.values["load_power_s"] = ps.ACOutputActivePowerS
		d.values["load_power_t"] = ps.ACOutputActivePowerT
		d.values["load_power"] = ps.ACOutputTotalActivePower
		d.values["ac_output_apparent_power_r"] = ps.ACOutputApparentPowerR
		d.values["ac_output_apparent_power_s"] = ps.ACOutputApparentPowerS
		d.values["ac_output_apparent_power_t"] = ps.ACOutputApparentPowerT
		d.values["ac_output_apparent_power"] = ps.ACOutputTotalApparent
		d.values["load_percent"] = ps.ACOutputPowerPercentage
	}

	if _, modName, err := d.client.QueryWorkingMode(); err == nil {
		d.values["inverter_mode"] = modName
	}

	if cfs, err := d.client.QueryCurrentFaultStatus(); err == nil {
		d.values["fault_code"] = cfs.Code
		d.values["fault_description"] = cfs.Description
	}

	if ws, err := d.client.QueryWarningStatus(); err == nil {
		for _, wd := range warningDefs {
			d.values[wd.id] = wd.get(ws)
		}
		active := ws.ActiveNames()
		d.values["has_warning"] = len(active) > 0
		if len(active) == 0 {
			d.values["warning_summary"] = "None"
		} else {
			d.values["warning_summary"] = strings.Join(active, ", ")
		}
	}

	now := time.Now()
	if d.forceSettings || gs.SettingChangeBit || now.Sub(d.lastSettingsPoll) >= 30*time.Second {
		d.pollSettings()
		d.lastSettingsPoll = now
		d.forceSettings = false
	}
	if d.lastEnergyPoll.IsZero() || now.Sub(d.lastEnergyPoll) >= 60*time.Second {
		d.pollEnergy(now)
		d.lastEnergyPoll = now
	}

	return model.Reading{Timestamp: time.Now().UTC(), Values: cloneMap(d.values)}, nil
}

func (d *Driver) pollSettings() {
	if flags, err := d.client.QueryFlagStatus(); err == nil {
		d.values["mute_buzzer"] = flags.MuteBuzzer
		d.values["mute_buzzer_standby"] = flags.MuteBuzzerInStandby
		d.values["mute_buzzer_bat_dischg"] = flags.MuteBuzzerOnlyOnBatDischg
		d.values["generator_as_ac_input"] = flags.GeneratorAsACInput
		d.values["wide_ac_input_range"] = flags.WideACInputRange
		d.values["ng_relay_function"] = flags.NGRelayFunction
	}
	if hecs, err := d.client.QueryEnergyControlStatus(); err == nil {
		d.values["solar_energy_priority"] = hecs.SolarEnergyPriority
		d.values["allow_solar_charge_battery"] = hecs.SolarChargeBattery
		d.values["allow_ac_charge_battery"] = hecs.ACChargeBattery
		d.values["allow_feed_to_grid"] = hecs.FeedPowerToUtility
		d.values["allow_battery_discharge_solar_normal"] = hecs.BatDischargeToLoadSolarNormal
		d.values["allow_battery_discharge_solar_loss"] = hecs.BatDischargeToLoadSolarLoss
		d.values["allow_battery_feed_solar_normal"] = hecs.BatDischargeToGridSolarNormal
		d.values["allow_battery_feed_solar_loss"] = hecs.BatDischargeToGridSolarLoss

		// Derived SolarPower MyPower Management selectors
		if hecs.SolarChargeBattery && hecs.ACChargeBattery {
			d.values["battery_charging_source"] = "PV and Grid"
		} else if hecs.SolarChargeBattery {
			d.values["battery_charging_source"] = "PV Only"
		} else {
			d.values["battery_charging_source"] = "None"
		}
		if hecs.BatDischargeToLoadSolarNormal {
			d.values["load_supply_pv_available"] = "PV - Battery - Grid"
		} else {
			d.values["load_supply_pv_available"] = "PV - Grid - Battery"
		}
		if hecs.BatDischargeToLoadSolarLoss {
			d.values["load_supply_pv_unavailable"] = "Battery - Grid"
		} else {
			d.values["load_supply_pv_unavailable"] = "Grid - Battery"
		}
	}
	if dmCode, _, err := d.client.QueryMachineModel(); err == nil {
		for _, opt := range machineModelOptions {
			if strings.HasPrefix(opt, dmCode+" ") {
				d.values["machine_model"] = opt
				break
			}
		}
	}
	if bs, err := d.client.QueryBatterySettings(); err == nil {
		d.lastBattSettings = bs
		d.values["max_charge_current"] = roundTo(bs.MaxChargeCurrent, 1)
		d.values["max_ac_charge_current"] = roundTo(bs.MaxACChargeCurrent, 1)
		d.values["max_discharge_current_hybrid"] = bs.MaxDischargeCurrentHybrid
		d.values["bulk_charge_voltage"] = roundTo(bs.ConstantChargeVoltage, 1)
		d.values["float_charge_voltage"] = roundTo(bs.FloatChargeVoltage, 1)
		d.values["battery_under_voltage"] = roundTo(bs.UnderVoltage, 1)
		d.values["battery_under_back_voltage"] = roundTo(bs.UnderBackVoltage, 1)
		d.values["battery_weak_voltage"] = roundTo(bs.WeakVoltageHybrid, 1)
		d.values["battery_weak_back_voltage"] = roundTo(bs.WeakBackVoltageHybrid, 1)
		d.values["float_stop_charge_current"] = roundTo(bs.FloatStopChargeCurrent, 1)
		d.values["float_keep_charge_time"] = bs.FloatKeepChargeTimeMin
		d.values["float_resume_charge_voltage"] = roundTo(bs.FloatResumeChargeVoltage, 1)
		d.values["ac_charger_keep_battery_enabled"] = bs.ACChargerKeepBatteryEnabled
		d.values["ac_charger_keep_battery_voltage"] = roundTo(bs.ACChargerKeepBatteryVoltage, 1)
		d.values["battery_temp_compensation"] = roundTo(bs.TempSensorCompensationMV, 1)
		d.values["battery_type"] = bs.BatteryType
	}
	if gpmp, err := d.client.QueryMaxGridFeedPower(); err == nil {
		d.values["max_grid_feed_power"] = gpmp
	}
	if opmp, err := d.client.QueryMaxOutputPower(); err == nil {
		d.values["max_output_power"] = opmp
	}
	if gov, err := d.client.QueryGridVoltageRange(); err == nil {
		d.values["grid_high_voltage"] = roundTo(gov.High, 1)
		d.values["grid_low_voltage"] = roundTo(gov.Low, 1)
	}
	if gof, err := d.client.QueryGridFrequencyRange(); err == nil {
		d.values["grid_high_frequency"] = roundTo(gof.High, 2)
		d.values["grid_low_frequency"] = roundTo(gof.Low, 2)
	}
	if glthv, err := d.client.QueryGridLongTimeHighVoltage(); err == nil {
		d.values["grid_long_time_high_voltage"] = roundTo(glthv, 1)
	}
	if ft, err := d.client.QueryFeedWaitTime(); err == nil {
		d.values["feed_wait_time"] = ft
	}
	if sv, err := d.client.QuerySolarVoltageRange(); err == nil {
		d.values["solar_high_voltage"] = roundTo(sv.High, 1)
		d.values["solar_low_voltage"] = roundTo(sv.Low, 1)
	}
	if mpptv, err := d.client.QueryMPPTVoltageRange(); err == nil {
		d.values["mppt_high_voltage"] = roundTo(mpptv.High, 1)
		d.values["mppt_low_voltage"] = roundTo(mpptv.Low, 1)
	}
	if _, lstLabel, err := d.client.QueryLCDSleepTime(); err == nil {
		d.values["lcd_sleep_time"] = lstLabel
	}
	if acct, err := d.client.QueryACChargeTimeBucket(); err == nil {
		d.values["ac_charge_time_bucket"] = acct.String()
	}
	if aclt, err := d.client.QueryACLoadTimeBucket(); err == nil {
		d.values["ac_load_time_bucket"] = aclt.String()
	}
	if fpadj, err := d.client.QueryFeedPowerCalibration(); err == nil {
		d.values["feed_power_cal_total"] = fpadj.Total
		d.values["feed_power_cal_r"] = fpadj.R
		d.values["feed_power_cal_s"] = fpadj.S
		d.values["feed_power_cal_t"] = fpadj.T
	}
	if pf, err := d.client.QueryFeedPowerFactor(); err == nil {
		d.values["feed_power_factor"] = roundTo(pf, 2)
	}
	if aapf, err := d.client.QueryAutoAdjustPF(); err == nil {
		d.lastAutoPF = aapf
		d.values["auto_adjust_pf_enabled"] = aapf.Enabled
		d.values["auto_adjust_pf_start_percent"] = aapf.StartPercent
		d.values["auto_adjust_pf_min"] = roundTo(aapf.MinPF, 2)
	}
	if ple, err := d.client.QueryAllowPhaseLoss(); err == nil {
		d.values["allow_phase_loss"] = ple
	}
	if piri, err := d.client.QueryRatedInfo(); err == nil {
		d.values["parallel_output_enabled"] = piri.ParallelOutputEnabled
		if piri.ACOutputRatedVoltage > 0 {
			d.values["ac_output_rated_voltage"] = fmt.Sprintf("%.0fV", math.Round(piri.ACOutputRatedVoltage))
		}
		if piri.ACInputRatedFrequency > 0 {
			d.values["ac_output_rated_frequency"] = fmt.Sprintf("%.0fHz", math.Round(piri.ACInputRatedFrequency))
		}
	}
}

func (d *Driver) pollEnergy(now time.Time) {
	if et, err := d.client.QueryTotalEnergy(); err == nil {
		d.values["total_pv_energy"] = et
	}
	if ed, err := d.client.QueryDailyEnergy(now.Year(), int(now.Month()), now.Day()); err == nil {
		d.values["day_pv_energy"] = roundTo(float64(ed)/1000.0, 2)
	}
	if em, err := d.client.QueryMonthlyEnergy(now.Year(), int(now.Month())); err == nil {
		d.values["month_pv_energy"] = roundTo(float64(em)/1000.0, 1)
	}
	if ey, err := d.client.QueryYearlyEnergy(now.Year()); err == nil {
		d.values["year_pv_energy"] = roundTo(float64(ey)/1000.0, 1)
	}
}

func (d *Driver) Write(_ context.Context, entityID string, value any) error {
	if d.client == nil {
		return fmt.Errorf("pi17: not connected")
	}

	var err error
	switch entityID {
	case "machine_model":
		s := strings.TrimSpace(fmt.Sprint(value))
		code := s
		if len(s) >= 3 {
			code = s[:3]
		}
		err = d.client.SetMachineModel(code)
	case "battery_charging_source":
		switch strings.TrimSpace(fmt.Sprint(value)) {
		case "PV and Grid":
			if err = d.client.SetEnergyDistribution('A', true); err == nil {
				err = d.client.SetEnergyDistribution('B', true)
			}
		case "PV Only":
			if err = d.client.SetEnergyDistribution('A', true); err == nil {
				err = d.client.SetEnergyDistribution('B', false)
			}
		case "None":
			if err = d.client.SetEnergyDistribution('A', false); err == nil {
				err = d.client.SetEnergyDistribution('B', false)
			}
		default:
			return fmt.Errorf("invalid battery_charging_source %q", value)
		}
	case "load_supply_pv_available":
		switch strings.TrimSpace(fmt.Sprint(value)) {
		case "PV - Battery - Grid":
			err = d.client.SetEnergyDistribution('D', true)
		case "PV - Grid - Battery":
			err = d.client.SetEnergyDistribution('D', false)
		default:
			return fmt.Errorf("invalid load_supply_pv_available %q", value)
		}
	case "load_supply_pv_unavailable":
		switch strings.TrimSpace(fmt.Sprint(value)) {
		case "Battery - Grid":
			err = d.client.SetEnergyDistribution('E', true)
		case "Grid - Battery":
			err = d.client.SetEnergyDistribution('E', false)
		default:
			return fmt.Errorf("invalid load_supply_pv_unavailable %q", value)
		}
	case "ac_output_rated_voltage":
		s := strings.TrimSuffix(strings.TrimSpace(fmt.Sprint(value)), "V")
		v, perr := strconv.Atoi(s)
		if perr != nil {
			return fmt.Errorf("invalid ac_output_rated_voltage %q", value)
		}
		err = d.client.SetACOutputVoltage(v)
	case "ac_output_rated_frequency":
		s := strings.TrimSuffix(strings.TrimSpace(fmt.Sprint(value)), "Hz")
		v, perr := strconv.Atoi(s)
		if perr != nil {
			return fmt.Errorf("invalid ac_output_rated_frequency %q", value)
		}
		err = d.client.SetACOutputFrequency(v)
	case "solar_energy_priority":
		idx := idxIgnoreCase(sepOptions, fmt.Sprint(value))
		if idx < 0 {
			return fmt.Errorf("invalid solar_energy_priority %q", value)
		}
		err = d.client.SetSolarEnergyPriority(idx)
	case "allow_solar_charge_battery":
		err = d.client.SetEnergyDistribution('A', parseBoolish(value))
	case "allow_ac_charge_battery":
		err = d.client.SetEnergyDistribution('B', parseBoolish(value))
	case "allow_feed_to_grid":
		err = d.client.SetEnergyDistribution('C', parseBoolish(value))
	case "allow_battery_discharge_solar_normal":
		err = d.client.SetEnergyDistribution('D', parseBoolish(value))
	case "allow_battery_discharge_solar_loss":
		err = d.client.SetEnergyDistribution('E', parseBoolish(value))
	case "allow_battery_feed_solar_normal":
		err = d.client.SetEnergyDistribution('F', parseBoolish(value))
	case "allow_battery_feed_solar_loss":
		err = d.client.SetEnergyDistribution('G', parseBoolish(value))
	case "ac_charge_time_bucket":
		s, e, perr := parseTimeRange(fmt.Sprint(value))
		if perr != nil {
			return perr
		}
		err = d.client.SetACChargeTimeBucket(s, e)
	case "ac_load_time_bucket":
		s, e, perr := parseTimeRange(fmt.Sprint(value))
		if perr != nil {
			return perr
		}
		err = d.client.SetACLoadTimeBucket(s, e)
	case "battery_type":
		idx := idxIgnoreCase(battTypeOptions, fmt.Sprint(value))
		if idx < 0 {
			return fmt.Errorf("invalid battery_type %q", value)
		}
		err = d.client.SetBatteryType(idx)
	case "max_charge_current":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetMaxChargeCurrent(v)
	case "max_ac_charge_current":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetMaxACChargeCurrent(v)
	case "max_discharge_current_hybrid":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetBatteryMaxDischargeCurrentHybrid(int(math.Round(v)))
	case "bulk_charge_voltage", "float_charge_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		bs, berr := d.ensureBattSettings()
		if berr != nil {
			return berr
		}
		cv, fl := bs.ConstantChargeVoltage, bs.FloatChargeVoltage
		if entityID == "bulk_charge_voltage" {
			cv = v
		} else {
			fl = v
		}
		err = d.client.SetChargeVoltages(cv, fl)
	case "battery_under_voltage", "battery_under_back_voltage", "battery_weak_voltage", "battery_weak_back_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		bs, berr := d.ensureBattSettings()
		if berr != nil {
			return berr
		}
		u, ub, w, wb := bs.UnderVoltage, bs.UnderBackVoltage, bs.WeakVoltageHybrid, bs.WeakBackVoltageHybrid
		switch entityID {
		case "battery_under_voltage":
			u = v
		case "battery_under_back_voltage":
			ub = v
		case "battery_weak_voltage":
			w = v
		case "battery_weak_back_voltage":
			wb = v
		}
		err = d.client.SetBatteryDischargeVoltages(u, ub, w, wb)
	case "float_stop_charge_current", "float_keep_charge_time", "float_resume_charge_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		bs, berr := d.ensureBattSettings()
		if berr != nil {
			return berr
		}
		stopA, keepMin, resV := bs.FloatStopChargeCurrent, bs.FloatKeepChargeTimeMin, bs.FloatResumeChargeVoltage
		switch entityID {
		case "float_stop_charge_current":
			stopA = v
		case "float_keep_charge_time":
			keepMin = int(math.Round(v))
		case "float_resume_charge_voltage":
			resV = v
		}
		err = d.client.SetFloatChargerApp(stopA, keepMin, resV)
	case "ac_charger_keep_battery_enabled", "ac_charger_keep_battery_voltage":
		bs, berr := d.ensureBattSettings()
		if berr != nil {
			return berr
		}
		en, volt := bs.ACChargerKeepBatteryEnabled, bs.ACChargerKeepBatteryVoltage
		if entityID == "ac_charger_keep_battery_enabled" {
			en = parseBoolish(value)
		} else {
			v, perr := parseFloatVal(value)
			if perr != nil {
				return perr
			}
			volt = v
		}
		err = d.client.SetACChargerKeepBattery(en, volt)
	case "battery_temp_compensation":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetBatteryTempCompensation(v)
	case "battery_self_test":
		err = d.client.TriggerBatterySelfTest()
	case "max_grid_feed_power":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetMaxGridFeedPower(int(math.Round(v)))
	case "max_output_power":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetMaxOutputPower(int(math.Round(v)))
	case "grid_high_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetGridHighVoltage(v)
	case "grid_low_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetGridLowVoltage(v)
	case "grid_long_time_high_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetGridLongTimeHighVoltage(v)
	case "grid_high_frequency":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetGridHighFrequency(v)
	case "grid_low_frequency":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetGridLowFrequency(v)
	case "feed_wait_time":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetFeedWaitTime(int(math.Round(v)))
	case "feed_power_factor":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetFeedPowerFactor(v)
	case "auto_adjust_pf_enabled", "auto_adjust_pf_start_percent", "auto_adjust_pf_min":
		aapf, aerr := d.ensureAutoPF()
		if aerr != nil {
			return aerr
		}
		en, pct, minPF := aapf.Enabled, aapf.StartPercent, aapf.MinPF
		switch entityID {
		case "auto_adjust_pf_enabled":
			en = parseBoolish(value)
		case "auto_adjust_pf_start_percent":
			v, perr := parseFloatVal(value)
			if perr != nil {
				return perr
			}
			pct = int(math.Round(v))
		case "auto_adjust_pf_min":
			v, perr := parseFloatVal(value)
			if perr != nil {
				return perr
			}
			minPF = v
		}
		err = d.client.SetAutoAdjustPF(en, pct, minPF)
	case "feed_power_cal_total", "feed_power_cal_r", "feed_power_cal_s", "feed_power_cal_t":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		phase := ""
		switch entityID {
		case "feed_power_cal_r":
			phase = "R"
		case "feed_power_cal_s":
			phase = "S"
		case "feed_power_cal_t":
			phase = "T"
		}
		err = d.client.SetFeedPowerCalibration(phase, int(math.Round(v)))
	case "allow_phase_loss":
		err = d.client.SetAllowPhaseLoss(parseBoolish(value))
	case "solar_high_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetSolarHighVoltage(v)
	case "solar_low_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetSolarLowVoltage(v)
	case "mppt_high_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetMPPTHighVoltage(v)
	case "mppt_low_voltage":
		v, perr := parseFloatVal(value)
		if perr != nil {
			return perr
		}
		err = d.client.SetMPPTLowVoltage(v)
	case "load_output_enabled":
		err = d.client.SetLoadOutputEnable(parseBoolish(value))
	case "mute_buzzer":
		err = d.client.SetFlag('A', parseBoolish(value))
	case "mute_buzzer_standby":
		err = d.client.SetFlag('B', parseBoolish(value))
	case "mute_buzzer_bat_dischg":
		err = d.client.SetFlag('C', parseBoolish(value))
	case "generator_as_ac_input":
		err = d.client.SetFlag('D', parseBoolish(value))
	case "wide_ac_input_range":
		err = d.client.SetFlag('E', parseBoolish(value))
	case "ng_relay_function":
		err = d.client.SetFlag('F', parseBoolish(value))
	case "parallel_output_enabled":
		err = d.client.SetParallelOutputEnable(parseBoolish(value))
	case "lcd_sleep_time":
		code, ok := lcdSleepMap[strings.TrimSpace(fmt.Sprint(value))]
		if !ok {
			return fmt.Errorf("invalid lcd_sleep_time %q", value)
		}
		err = d.client.SetLCDSleepTime(code)
	case "sync_clock":
		err = d.client.SetDateTime(time.Now())
	case "restore_defaults":
		err = d.client.RestoreDefaults()
	default:
		return fmt.Errorf("pi17: entity %q is not writable", entityID)
	}

	if err == nil {
		d.forceSettings = true
	}
	return err
}

func (d *Driver) ensureBattSettings() (*BatterySettings, error) {
	if d.lastBattSettings != nil {
		return d.lastBattSettings, nil
	}
	bs, err := d.client.QueryBatterySettings()
	if err != nil {
		return nil, fmt.Errorf("read sibling battery settings: %w", err)
	}
	d.lastBattSettings = bs
	return bs, nil
}

func (d *Driver) ensureAutoPF() (*AutoAdjustPF, error) {
	if d.lastAutoPF != nil {
		return d.lastAutoPF, nil
	}
	aapf, err := d.client.QueryAutoAdjustPF()
	if err != nil {
		return nil, fmt.Errorf("read sibling AAPF settings: %w", err)
	}
	d.lastAutoPF = aapf
	return aapf, nil
}

func (d *Driver) Close() error {
	if d.socatCancel != nil {
		d.socatCancel()
		d.socatCancel = nil
	}
	d.socat = nil
	d.client = nil
	if d.port != nil {
		err := d.port.Close()
		d.port = nil
		return err
	}
	return nil
}

func parseTimeRange(s string) (string, string, error) {
	parts := strings.Split(strings.TrimSpace(s), "-")
	if len(parts) != 2 {
		return "", "", fmt.Errorf("invalid time range %q (expected HH:MM-HH:MM)", s)
	}
	clean := func(p string) (string, error) {
		p = strings.ReplaceAll(strings.TrimSpace(p), ":", "")
		if len(p) != 4 {
			return "", fmt.Errorf("invalid HH:MM %q", p)
		}
		if _, err := strconv.Atoi(p); err != nil {
			return "", fmt.Errorf("invalid HH:MM %q", p)
		}
		return p, nil
	}
	a, err := clean(parts[0])
	if err != nil {
		return "", "", err
	}
	b, err := clean(parts[1])
	if err != nil {
		return "", "", err
	}
	return a, b, nil
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func roundTo(v float64, prec int) float64 {
	pow := math.Pow(10, float64(prec))
	return math.Round(v*pow) / pow
}

func parseFloatVal(v any) (float64, error) {
	return strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v)), 64)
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

func idxIgnoreCase(opts []string, s string) int {
	s = strings.TrimSpace(s)
	for i, o := range opts {
		if strings.EqualFold(o, s) {
			return i
		}
	}
	return -1
}

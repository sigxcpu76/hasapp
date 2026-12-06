package console

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/stream"
)

func init() {
	driver.Register(meta, func(cfg model.DeviceConfig) (driver.Driver, error) {
		return &Driver{
			cfg:       cfg,
			logger:    slog.Default().With("driver", meta.ID, "device", cfg.ID),
			batteries: make(map[int]*BatterySnapshot),
		}, nil
	})
}

var meta = driver.Metadata{
	ID:           "pylontech_console",
	Name:         "Pylontech Battery Bank (RS232 Console Multi-Pack)",
	Manufacturer: "Pylontech",
	Category:     model.CategoryBattery,
	Description:  "Pylontech RS232 console protocol (115200 8N1) or Serial-over-TCP. Auto-discovers 1–16 stacked packs, publishes Bank + per-battery child HA devices (via_device) with all cell voltages, fault registers, lifetime stats, and automatic 24h RTC clock sync.",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnTCP,
	},
	DefaultBaud: 115200,
}

// Driver polls a stacked Pylontech battery bank via the RS232 console CLI.
type Driver struct {
	cfg    model.DeviceConfig
	logger *slog.Logger

	client        *Client
	mu            sync.RWMutex
	batteries     map[int]*BatterySnapshot
	lastCellPoll  time.Time
	lastStatPoll  time.Time
	lastClockSync time.Time
	forceFull     bool
}

var (
	_ driver.SubDeviceProvider = (*Driver)(nil)
	_ driver.RawCommander      = (*Driver)(nil)
)

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	p0, p1, p2, p3 := model.IntPtr(0), model.IntPtr(1), model.IntPtr(2), model.IntPtr(3)
	return []model.Entity{
		{ID: "battery_count", Name: "Battery Pack Count", Component: model.ComponentSensor, StateClass: "measurement", EntityCategory: "diagnostic", Precision: p0},
		{ID: "battery_voltage", Name: "Bank Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
		{ID: "battery_current", Name: "Bank Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: p2},
		{ID: "battery_average_current", Name: "Average Pack Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", EntityCategory: "diagnostic", Precision: p2},
		{ID: "battery_power", Name: "Bank Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p1},
		{ID: "charge_power", Name: "Charge Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p1},
		{ID: "discharge_power", Name: "Discharge Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p1},
		{ID: "battery_soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: p1},
		{ID: "remaining_capacity", Name: "Remaining Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", Precision: p2},
		{ID: "total_capacity", Name: "Total Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: p2},
		{ID: "remaining_energy", Name: "Remaining Energy", Component: model.ComponentSensor, DeviceClass: "energy_storage", StateClass: "measurement", Unit: "kWh", Precision: p2},
		{ID: "total_energy", Name: "Total Energy", Component: model.ComponentSensor, DeviceClass: "energy_storage", StateClass: "measurement", Unit: "kWh", EntityCategory: "diagnostic", Precision: p2},
		{ID: "battery_temperature", Name: "Average Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
		{ID: "temperature_min", Name: "Min Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
		{ID: "temperature_max", Name: "Max Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
		{ID: "mosfet_temperature", Name: "MOSFET Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: p1},
		{ID: "cell_voltage_min", Name: "Min Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
		{ID: "cell_voltage_max", Name: "Max Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
		{ID: "cell_voltage_delta", Name: "Cell Voltage Delta", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "mV", Precision: p1},
		{ID: "battery_soh", Name: "Average SOH", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", EntityCategory: "diagnostic", Precision: p1},
		{ID: "battery_soh_min", Name: "Min Pack SOH", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", EntityCategory: "diagnostic", Precision: p1},
		{ID: "cycle_count", Name: "Average Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p1},
		{ID: "cycle_count_max", Name: "Max Pack Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
		{ID: "balancing_cells", Name: "Balancing Cell Count", Component: model.ComponentSensor, StateClass: "measurement", EntityCategory: "diagnostic", Precision: p0},
		{ID: "base_status", Name: "Base Status", Component: model.ComponentSensor, Icon: "mdi:battery-heart-variant"},
		{ID: "volt_status", Name: "Voltage Status", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
		{ID: "curr_status", Name: "Current Status", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
		{ID: "temp_status", Name: "Temperature Status", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
		{ID: "rtc_time", Name: "BMS RTC Time", Component: model.ComponentSensor, EntityCategory: "diagnostic"},

		// Binary status indicators
		{ID: "is_charging", Name: "Charging", Component: model.ComponentBinarySensor, DeviceClass: "battery_charging"},
		{ID: "is_discharging", Name: "Discharging", Component: model.ComponentBinarySensor},
		{ID: "is_balancing", Name: "Balancing", Component: model.ComponentBinarySensor, EntityCategory: "diagnostic"},
		{ID: "heater_on", Name: "Heater Active", Component: model.ComponentBinarySensor, DeviceClass: "heat", EntityCategory: "diagnostic"},
		{ID: "has_alarm", Name: "Alarm Active", Component: model.ComponentBinarySensor, DeviceClass: "problem"},

		// Action buttons
		{ID: "force_poll", Name: "Force Full Poll", Component: model.ComponentButton, EntityCategory: "config", Writable: true, Section: "System & Maintenance", Description: "Immediately refresh all pack details, cell voltages, and lifetime statistics."},
		{ID: "sync_clock", Name: "Sync BMS Clock", Component: model.ComponentButton, EntityCategory: "config", Writable: true, Section: "System & Maintenance", Description: "Synchronize master BMS RTC to current system time (also runs automatically every 24h)."},
	}
}

// SubDevices returns one child HA device (linked via via_device) per discovered physical battery pack.
func (d *Driver) SubDevices() []model.SubDevice {
	d.mu.RLock()
	defer d.mu.RUnlock()

	ids := make([]int, 0, len(d.batteries))
	for id := range d.batteries {
		ids = append(ids, id)
	}
	sort.Ints(ids)

	p0, p1, p2, p3 := model.IntPtr(0), model.IntPtr(1), model.IntPtr(2), model.IntPtr(3)
	out := make([]model.SubDevice, 0, len(ids))

	for _, id := range ids {
		snap := d.batteries[id]
		pfx := fmt.Sprintf("bat%d_", id)
		mfg := meta.Manufacturer
		if snap.Info.Manufacturer != "" {
			mfg = snap.Info.Manufacturer
		}
		mod := "Pylontech Battery"
		if snap.Info.DeviceName != "" {
			mod = snap.Info.DeviceName
		}

		ents := []model.Entity{
			{ID: pfx + "voltage", Name: "Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
			{ID: pfx + "current", Name: "Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: p2},
			{ID: pfx + "power", Name: "Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p1},
			{ID: pfx + "charge_power", Name: "Charge Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p1},
			{ID: pfx + "discharge_power", Name: "Discharge Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p1},
			{ID: pfx + "soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: p1},
			{ID: pfx + "soh", Name: "State of Health", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", EntityCategory: "diagnostic", Precision: p1},
			{ID: pfx + "remaining_ah", Name: "Remaining Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", Precision: p2},
			{ID: pfx + "total_ah", Name: "Total Capacity", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: p2},
			{ID: pfx + "remaining_kwh", Name: "Remaining Energy", Component: model.ComponentSensor, DeviceClass: "energy_storage", StateClass: "measurement", Unit: "kWh", Precision: p2},
			{ID: pfx + "total_kwh", Name: "Total Energy", Component: model.ComponentSensor, DeviceClass: "energy_storage", StateClass: "measurement", Unit: "kWh", EntityCategory: "diagnostic", Precision: p2},
			{ID: pfx + "temperature", Name: "Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
			{ID: pfx + "temp_min", Name: "Min Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
			{ID: pfx + "temp_max", Name: "Max Cell Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
			{ID: pfx + "mosfet_temp", Name: "MOSFET Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", EntityCategory: "diagnostic", Precision: p1},
			{ID: pfx + "cell_min", Name: "Min Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
			{ID: pfx + "cell_max", Name: "Max Cell Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
			{ID: pfx + "cell_delta", Name: "Cell Voltage Delta", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "mV", Precision: p1},
			{ID: pfx + "min_cell_id", Name: "Lowest Cell Number", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "max_cell_id", Name: "Highest Cell Number", Component: model.ComponentSensor, EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "balancing_cells", Name: "Balancing Cell Count", Component: model.ComponentSensor, StateClass: "measurement", EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "cycles", Name: "Cycle Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "base_status", Name: "Base Status", Component: model.ComponentSensor},
			{ID: pfx + "bat_events", Name: "Battery Events", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
			{ID: pfx + "power_events", Name: "Power Events", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
			{ID: pfx + "system_fault", Name: "System Fault", Component: model.ComponentSensor, EntityCategory: "diagnostic"},
			{ID: pfx + "coc_times", Name: "Charge Over-Current Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "doc_times", Name: "Discharge Over-Current Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "ov_times", Name: "Over-Voltage Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "uv_times", Name: "Under-Voltage Count", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
			{ID: pfx + "is_balancing", Name: "Balancing", Component: model.ComponentBinarySensor, EntityCategory: "diagnostic"},
			{ID: pfx + "heater_on", Name: "Heater Active", Component: model.ComponentBinarySensor, DeviceClass: "heat", EntityCategory: "diagnostic"},
			{ID: pfx + "has_alarm", Name: "Alarm Active", Component: model.ComponentBinarySensor, DeviceClass: "problem"},
		}

		// Individual cell voltage sensors (Cell 01..15)
		cellCount := len(snap.Cells)
		if cellCount == 0 && snap.Info.CellNumber > 0 {
			cellCount = snap.Info.CellNumber
		}
		for c := 1; c <= cellCount; c++ {
			ents = append(ents, model.Entity{
				ID:             fmt.Sprintf("%scell_%02d_voltage", pfx, c),
				Name:           fmt.Sprintf("Cell %02d Voltage", c),
				Component:      model.ComponentSensor,
				DeviceClass:    "voltage",
				StateClass:     "measurement",
				Unit:           "V",
				EntityCategory: "diagnostic",
				Precision:      p3,
			})
		}

		out = append(out, model.SubDevice{
			ID:   fmt.Sprintf("battery_%d", id),
			Name: fmt.Sprintf("%s Battery %d", d.cfg.Name, id),
			Info: model.DeviceInfo{
				Manufacturer:    mfg,
				Model:           mod,
				SerialNumber:    snap.Info.Barcode,
				FirmwareVersion: snap.Info.MainSoftVer,
			},
			Entities: ents,
		})
	}
	return out
}

func (d *Driver) RawCommand(ctx context.Context, cmd string) (string, error) {
	if d.client == nil {
		return "", fmt.Errorf("pylontech_console: not connected")
	}
	return d.client.Command(ctx, cmd)
}

func (d *Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.client == nil {
		port, err := stream.NewPort(d.cfg.Connection, meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		d.client = NewClient(port, d.cfg.Connection.Timeout(), 1, d.logger)
	}

	summaries, err := d.client.QueryPwr(ctx)
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("pylontech_console pwr: %w", err)
	}
	if len(summaries) == 0 {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("pylontech_console: no battery packs detected")
	}

	out := model.DeviceInfo{
		Manufacturer: meta.Manufacturer,
		Model:        fmt.Sprintf("Pylontech Bank (%d packs)", len(summaries)),
	}
	if info, err := d.client.QueryInfo(ctx, summaries[0].ID); err == nil {
		if info.Manufacturer != "" {
			out.Manufacturer = info.Manufacturer
		}
		if info.DeviceName != "" {
			out.Model = fmt.Sprintf("%s Bank (%d packs)", info.DeviceName, len(summaries))
		}
		if info.Barcode != "" {
			out.SerialNumber = info.Barcode
		}
		if info.MainSoftVer != "" {
			out.FirmwareVersion = info.MainSoftVer
		}
	}
	d.forceFull = true
	return out, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.client == nil {
		return model.Reading{}, fmt.Errorf("pylontech_console: not connected")
	}

	summaries, err := d.client.QueryPwr(ctx)
	if err != nil {
		return model.Reading{}, err
	}

	now := time.Now()
	needCells := d.forceFull || d.lastCellPoll.IsZero() || now.Sub(d.lastCellPoll) >= 30*time.Second
	needStats := d.forceFull || d.lastStatPoll.IsZero() || now.Sub(d.lastStatPoll) >= 5*time.Minute
	d.forceFull = false

	d.mu.Lock()
	present := make(map[int]bool, len(summaries))
	ids := make([]int, 0, len(summaries))
	for _, s := range summaries {
		present[s.ID] = true
		ids = append(ids, s.ID)
		snap, ok := d.batteries[s.ID]
		if !ok {
			snap = &BatterySnapshot{ID: s.ID}
			d.batteries[s.ID] = snap
			needCells = true
			needStats = true
		}
		snap.Summary = s
	}
	for id := range d.batteries {
		if !present[id] {
			delete(d.batteries, id)
		}
	}
	sort.Ints(ids)
	d.mu.Unlock()

	for _, id := range ids {
		d.mu.RLock()
		snap := d.batteries[id]
		needInfo := snap.Info.DeviceName == ""
		d.mu.RUnlock()

		if needInfo {
			if info, err := d.client.QueryInfo(ctx, id); err == nil {
				d.mu.Lock()
				snap.Info = info
				d.mu.Unlock()
			}
		}
		if needCells {
			if detail, err := d.client.QueryPwrDetail(ctx, id); err == nil {
				d.mu.Lock()
				snap.Detail = detail
				d.mu.Unlock()
			}
			if cells, err := d.client.QueryBat(ctx, id); err == nil {
				d.mu.Lock()
				snap.Cells = cells
				d.mu.Unlock()
			}
		}
		if needStats {
			if st, err := d.client.QueryStat(ctx, id); err == nil {
				d.mu.Lock()
				snap.Stats = st
				d.mu.Unlock()
			}
		}
		d.mu.Lock()
		snap.ComputeDerived()
		d.mu.Unlock()
	}

	if needCells {
		d.lastCellPoll = now
	}
	if needStats {
		d.lastStatPoll = now
	}

	// Automatic periodic RTC clock sync every 24h.
	if d.lastClockSync.IsZero() || now.Sub(d.lastClockSync) >= 24*time.Hour {
		if err := d.client.SyncTime(ctx, now); err == nil {
			d.lastClockSync = now
			d.logger.Info("synchronized Pylontech BMS RTC clock")
		}
	}

	d.mu.RLock()
	ordered := make([]*BatterySnapshot, 0, len(ids))
	for _, id := range ids {
		ordered = append(ordered, d.batteries[id])
	}
	bank := AggregateBank(ordered, now)

	vals := map[string]any{
		"battery_count":           bank.BatteryCount,
		"battery_voltage":         roundTo(bank.VoltageV, 3),
		"battery_current":         roundTo(bank.CurrentA, 2),
		"battery_average_current": roundTo(bank.AverageCurrentA, 2),
		"battery_power":           roundTo(bank.PowerW, 1),
		"charge_power":            roundTo(bank.ChargePowerW, 1),
		"discharge_power":         roundTo(bank.DischargePowerW, 1),
		"battery_soc":             roundTo(bank.SOC, 1),
		"remaining_capacity":      roundTo(bank.RemainingAh, 2),
		"total_capacity":          roundTo(bank.TotalAh, 2),
		"remaining_energy":        roundTo(bank.RemainingKWh, 2),
		"total_energy":            roundTo(bank.TotalKWh, 2),
		"battery_temperature":     roundTo(bank.TemperatureC, 1),
		"temperature_min":         roundTo(bank.TempLowC, 1),
		"temperature_max":         roundTo(bank.TempHighC, 1),
		"cell_voltage_min":        roundTo(bank.CellVoltLowV, 3),
		"cell_voltage_max":        roundTo(bank.CellVoltHighV, 3),
		"cell_voltage_delta":      roundTo(bank.CellDeltaMV, 1),
		"balancing_cells":         bank.BalancingCells,
		"base_status":             bank.BaseStatus,
		"volt_status":             bank.VoltStatus,
		"curr_status":             bank.CurrStatus,
		"temp_status":             bank.TempStatus,
		"rtc_time":                bank.RTCTime,
		"is_charging":             strings.EqualFold(bank.BaseStatus, "Charge"),
		"is_discharging":          strings.EqualFold(bank.BaseStatus, "Dischg"),
		"is_balancing":            bank.AnyBalancing,
		"heater_on":               bank.HeaterOn,
		"has_alarm":               bank.HasAlarm,
	}
	if bank.HasMosfetTemp {
		vals["mosfet_temperature"] = roundTo(bank.MosfetTempC, 1)
	}
	if bank.HasSOH {
		vals["battery_soh"] = roundTo(bank.SOH, 1)
		vals["battery_soh_min"] = roundTo(bank.SOHMin, 1)
	}
	if bank.HasCycles {
		vals["cycle_count"] = roundTo(bank.CycleCount, 1)
		vals["cycle_count_max"] = bank.CycleCountMax
	}

	// Populate per-battery child device values.
	for _, snap := range ordered {
		pfx := fmt.Sprintf("bat%d_", snap.ID)
		vals[pfx+"voltage"] = roundTo(snap.Summary.VoltageV, 3)
		vals[pfx+"current"] = roundTo(snap.Summary.CurrentA, 2)
		vals[pfx+"power"] = roundTo(snap.PowerW, 1)
		vals[pfx+"charge_power"] = roundTo(snap.ChargePowerW, 1)
		vals[pfx+"discharge_power"] = roundTo(snap.DischargePowerW, 1)
		vals[pfx+"soc"] = roundTo(snap.Summary.SOC, 1)
		vals[pfx+"remaining_ah"] = roundTo(snap.RemainingAh, 2)
		vals[pfx+"total_ah"] = roundTo(snap.TotalAh, 2)
		vals[pfx+"remaining_kwh"] = roundTo(snap.RemainingKWh, 2)
		vals[pfx+"total_kwh"] = roundTo(snap.TotalKWh, 2)
		vals[pfx+"temperature"] = roundTo(snap.Summary.TemperatureC, 1)
		vals[pfx+"temp_min"] = roundTo(snap.Summary.TempLowC, 1)
		vals[pfx+"temp_max"] = roundTo(snap.Summary.TempHighC, 1)
		if snap.Summary.HasMosfetTemp {
			vals[pfx+"mosfet_temp"] = roundTo(snap.Summary.MosfetTempC, 1)
		}
		vals[pfx+"cell_min"] = roundTo(snap.Summary.CellVoltLowV, 3)
		vals[pfx+"cell_max"] = roundTo(snap.Summary.CellVoltHighV, 3)
		vals[pfx+"cell_delta"] = roundTo(snap.CellDeltaMV, 1)
		if snap.MinCellID > 0 {
			vals[pfx+"min_cell_id"] = snap.MinCellID
		}
		if snap.MaxCellID > 0 {
			vals[pfx+"max_cell_id"] = snap.MaxCellID
		}
		vals[pfx+"balancing_cells"] = snap.BalancingCells
		vals[pfx+"base_status"] = snap.Summary.BaseStatus
		vals[pfx+"is_balancing"] = snap.AnyBalancing
		vals[pfx+"heater_on"] = snap.HeaterOn
		vals[pfx+"has_alarm"] = snap.HasAlarm
		if snap.Detail.HasDetail {
			vals[pfx+"bat_events"] = snap.Detail.BatEvents
			vals[pfx+"power_events"] = snap.Detail.PowerEvents
			vals[pfx+"system_fault"] = snap.Detail.SystemFault
		}
		if snap.Stats.HasStats {
			vals[pfx+"soh"] = roundTo(snap.Stats.SOH, 1)
			vals[pfx+"cycles"] = snap.Stats.CycleTimes
			vals[pfx+"coc_times"] = snap.Stats.COCTimes
			vals[pfx+"doc_times"] = snap.Stats.DOCTimes
			vals[pfx+"ov_times"] = snap.Stats.BatOVTimes
			vals[pfx+"uv_times"] = snap.Stats.BatUVTimes
		}
		for _, cell := range snap.Cells {
			vals[fmt.Sprintf("%scell_%02d_voltage", pfx, cell.Index+1)] = roundTo(cell.VoltageV, 3)
		}
	}
	d.mu.RUnlock()

	return model.Reading{Timestamp: now.UTC(), Values: vals}, nil
}

func (d *Driver) Write(ctx context.Context, entityID string, _ any) error {
	if d.client == nil {
		return fmt.Errorf("pylontech_console: not connected")
	}
	switch entityID {
	case "force_poll":
		d.forceFull = true
		return nil
	case "sync_clock":
		if err := d.client.SyncTime(ctx, time.Now()); err != nil {
			return err
		}
		d.lastClockSync = time.Now()
		return nil
	default:
		return fmt.Errorf("pylontech_console: entity %q is not writable", entityID)
	}
}

func (d *Driver) Close() error {
	if d.client != nil {
		err := d.client.Close()
		d.client = nil
		return err
	}
	return nil
}

package victron

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
			values: make(map[string]any),
		}, nil
	})
}

var meta = driver.Metadata{
	ID:           "victron_vedirect",
	Name:         "Victron VE.Direct (SmartShunt / BMV / MPPT)",
	Manufacturer: "Victron Energy",
	Category:     model.CategoryBattery,
	Description:  "Victron SmartShunt, BMV-700/712, and SmartSolar/BlueSolar MPPT devices over VE.Direct serial (19200 8N1) or serial-over-TCP.",
	SupportedConnections: []model.ConnectionType{
		model.ConnSerial,
		model.ConnTCP,
	},
	DefaultBaud: 19200,
}

var pidNames = map[string]string{
	"0xA389": "SmartShunt 500A/50mV",
	"0xA38A": "SmartShunt 1000A/50mV",
	"0xA38B": "SmartShunt 2000A/50mV",
	"0xA381": "BMV-712 Smart",
	"0xA382": "BMV-712 Smart Rev2",
	"0x0203": "BMV-700",
	"0x0204": "BMV-702",
	"0x0205": "BMV-700H",
	"0xA053": "SmartSolar MPPT 75/15",
	"0xA054": "SmartSolar MPPT 75/10",
	"0xA055": "SmartSolar MPPT 100/15",
	"0xA056": "SmartSolar MPPT 100/30",
	"0xA057": "SmartSolar MPPT 100/50",
	"0xA058": "SmartSolar MPPT 150/35",
	"0xA05F": "SmartSolar MPPT 100/20",
	"0xA060": "SmartSolar MPPT 100/20 48V",
	"0xA061": "SmartSolar MPPT 150/45",
	"0xA062": "SmartSolar MPPT 150/60",
	"0xA063": "SmartSolar MPPT 150/70",
	"0xA064": "SmartSolar MPPT 150/85",
	"0xA065": "SmartSolar MPPT 150/100",
	"0xA066": "SmartSolar MPPT 250/60",
	"0xA067": "SmartSolar MPPT 250/70",
	"0xA068": "SmartSolar MPPT 250/85",
	"0xA069": "SmartSolar MPPT 250/100",
}

// Driver reads VE.Direct text protocol frames from Victron devices.
type Driver struct {
	cfg      model.DeviceConfig
	port     stream.Port
	portLock *sync.Mutex
	values   map[string]any
}

func (d *Driver) Metadata() driver.Metadata { return meta }

func (d *Driver) Entities() []model.Entity {
	p0, p1, p2, p3 := model.IntPtr(0), model.IntPtr(1), model.IntPtr(2), model.IntPtr(3)
	return []model.Entity{
		{ID: "battery_voltage", Name: "Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", Precision: p3},
		{ID: "aux_voltage", Name: "Auxiliary / Starter Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", EntityCategory: "diagnostic", Precision: p3},
		{ID: "midpoint_voltage", Name: "Mid-Point Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", EntityCategory: "diagnostic", Precision: p3},
		{ID: "midpoint_deviation", Name: "Mid-Point Deviation", Component: model.ComponentSensor, StateClass: "measurement", Unit: "%", EntityCategory: "diagnostic", Precision: p1},
		{ID: "battery_current", Name: "Battery Current", Component: model.ComponentSensor, DeviceClass: "current", StateClass: "measurement", Unit: "A", Precision: p3},
		{ID: "battery_power", Name: "Battery Power", Component: model.ComponentSensor, DeviceClass: "power", StateClass: "measurement", Unit: "W", Precision: p0},
		{ID: "battery_soc", Name: "State of Charge", Component: model.ComponentSensor, DeviceClass: "battery", StateClass: "measurement", Unit: "%", Precision: p1},
		{ID: "consumed_ah", Name: "Consumed Amp-Hours", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", Precision: p2},
		{ID: "time_to_go", Name: "Time to Go", Component: model.ComponentSensor, DeviceClass: "duration", StateClass: "measurement", Unit: "min", Precision: p0},
		{ID: "battery_temperature", Name: "Battery Temperature", Component: model.ComponentSensor, DeviceClass: "temperature", StateClass: "measurement", Unit: "°C", Precision: p1},
		{ID: "alarm_active", Name: "Alarm Active", Component: model.ComponentBinarySensor, DeviceClass: "problem"},
		{ID: "alarm_reason", Name: "Alarm Reason", Component: model.ComponentSensor, EntityCategory: "diagnostic"},

		// BMV / SmartShunt history counters (sent on alternating VE.Direct blocks)
		{ID: "cycle_count", Name: "Charge Cycles", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
		{ID: "full_discharges", Name: "Full Discharges", Component: model.ComponentSensor, StateClass: "total_increasing", EntityCategory: "diagnostic", Precision: p0},
		{ID: "deepest_discharge", Name: "Deepest Discharge", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: p2},
		{ID: "last_discharge", Name: "Last Discharge", Component: model.ComponentSensor, StateClass: "measurement", Unit: "Ah", EntityCategory: "diagnostic", Precision: p2},
		{ID: "cumulative_ah_drawn", Name: "Cumulative Ah Drawn", Component: model.ComponentSensor, StateClass: "total_increasing", Unit: "Ah", EntityCategory: "diagnostic", Precision: p1},
		{ID: "min_battery_voltage", Name: "Min Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", EntityCategory: "diagnostic", Precision: p3},
		{ID: "max_battery_voltage", Name: "Max Battery Voltage", Component: model.ComponentSensor, DeviceClass: "voltage", StateClass: "measurement", Unit: "V", EntityCategory: "diagnostic", Precision: p3},
		{ID: "discharged_energy", Name: "Total Discharged Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: p2},
		{ID: "charged_energy", Name: "Total Charged Energy", Component: model.ComponentSensor, DeviceClass: "energy", StateClass: "total_increasing", Unit: "kWh", Precision: p2},
	}
}

func (d *Driver) Connect(ctx context.Context) (model.DeviceInfo, error) {
	if d.port == nil {
		p, err := stream.NewPort(d.cfg.Connection, meta.DefaultBaud)
		if err != nil {
			return model.DeviceInfo{}, err
		}
		var lock *sync.Mutex
		if d.cfg.Connection.Type == model.ConnSerial {
			lock = serial.DefaultBusLocker.Lock(d.cfg.Connection.Address)
		} else {
			lock = &sync.Mutex{}
		}
		d.port = p
		d.portLock = lock
	}

	// Read one valid checksum-verified VE.Direct text block (pushed every ~1s).
	fields, err := d.readBlock(ctx, max(d.cfg.Connection.Timeout(), 2500*time.Millisecond))
	if err != nil {
		_ = d.Close()
		return model.DeviceInfo{}, fmt.Errorf("vedirect probe: %w", err)
	}
	applyFields(fields, d.values)

	modelName := meta.Name
	if pid := fields["PID"]; pid != "" {
		if known, ok := pidNames[strings.ToUpper(pid)]; ok {
			modelName = known
		} else if known, ok := pidNames[pid]; ok {
			modelName = known
		} else {
			modelName = "Victron VE.Direct (" + pid + ")"
		}
	}
	fw := formatFW(fields["FW"])

	return model.DeviceInfo{
		Manufacturer:    meta.Manufacturer,
		Model:           modelName,
		SerialNumber:    fields["SER#"],
		FirmwareVersion: fw,
	}, nil
}

func (d *Driver) Poll(ctx context.Context) (model.Reading, error) {
	if d.port == nil {
		return model.Reading{}, errors.New("vedirect: not connected")
	}
	fields, err := d.readBlock(ctx, max(d.cfg.Connection.Timeout(), 2500*time.Millisecond))
	if err != nil {
		return model.Reading{}, err
	}
	applyFields(fields, d.values)

	out := make(map[string]any, len(d.values))
	for k, v := range d.values {
		out[k] = v
	}
	return model.Reading{Timestamp: time.Now().UTC(), Values: out}, nil
}

func (d *Driver) Write(_ context.Context, entityID string, _ any) error {
	return fmt.Errorf("vedirect: entity %q is read-only", entityID)
}

func (d *Driver) Close() error {
	if d.port != nil {
		err := d.port.Close()
		d.port = nil
		return err
	}
	return nil
}

// readBlock reads from the VE.Direct stream until a complete, checksum-valid text block arrives.
func (d *Driver) readBlock(ctx context.Context, timeout time.Duration) (map[string]string, error) {
	d.portLock.Lock()
	defer d.portLock.Unlock()

	if err := d.port.Open(); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	var buf bytes.Buffer
	tmp := make([]byte, 256)

	for time.Now().Before(deadline) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rem := time.Until(deadline)
		if rem > 400*time.Millisecond {
			rem = 400 * time.Millisecond
		}
		_ = d.port.SetReadTimeout(rem)
		n, err := d.port.Read(tmp)
		if n > 0 {
			buf.Write(tmp[:n])
			if fields, ok := extractValidBlock(buf.Bytes()); ok {
				return fields, nil
			}
			// Prevent unbounded growth on noisy lines.
			if buf.Len() > 4096 {
				b := buf.Bytes()
				buf.Reset()
				buf.Write(b[len(b)-1024:])
			}
		}
		if err != nil && n == 0 && !isTimeoutErr(err) {
			_ = d.port.Close()
			return nil, fmt.Errorf("vedirect read: %w", err)
		}
	}
	return nil, fmt.Errorf("vedirect: timeout waiting for valid text block (%d bytes received)", buf.Len())
}

// extractValidBlock scans raw stream bytes for a complete `\r\n...\r\nChecksum\t<byte>`
// block whose modulo-256 byte sum equals 0. Async HEX frames (`:...\n`) are ignored.
func extractValidBlock(raw []byte) (map[string]string, bool) {
	marker := []byte("\r\nChecksum\t")
	searchFrom := 0
	for {
		idx := bytes.Index(raw[searchFrom:], marker)
		if idx < 0 {
			return nil, false
		}
		chkPos := searchFrom + idx + len(marker)
		if chkPos >= len(raw) {
			return nil, false // need 1 more byte for checksum value
		}
		blockEnd := chkPos + 1

		// Walk backwards from marker to find all candidate `\r\n` block starts.
		// A VE.Direct block always starts with `\r\n` (after the previous block's checksum byte).
		candidate := raw[:blockEnd]
		for start := 0; start < len(candidate)-len(marker); start++ {
			if candidate[start] != '\r' || candidate[start+1] != '\n' {
				continue
			}
			slice := candidate[start:]
			if verifyBlockChecksum(slice) {
				fields := parseBlockFields(slice)
				if len(fields) > 0 {
					return fields, true
				}
			}
		}
		searchFrom = blockEnd
	}
}

func verifyBlockChecksum(block []byte) bool {
	var sum byte
	inHex := false
	for i := 0; i < len(block); i++ {
		b := block[i]
		// Ignore interleaved VE.Direct async HEX frames (`:...\n`).
		if !inHex && b == ':' && (i == 0 || block[i-1] == '\n') {
			inHex = true
			continue
		}
		if inHex {
			if b == '\n' {
				inHex = false
			}
			continue
		}
		sum += b
	}
	return sum == 0
}

func parseBlockFields(block []byte) map[string]string {
	// Strip trailing `\r\nChecksum\t<byte>`.
	marker := []byte("\r\nChecksum\t")
	if idx := bytes.LastIndex(block, marker); idx >= 0 {
		block = block[:idx]
	}
	fields := make(map[string]string)
	for _, line := range bytes.Split(block, []byte("\r\n")) {
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		tab := bytes.IndexByte(line, '\t')
		if tab <= 0 {
			continue
		}
		k := string(line[:tab])
		v := string(line[tab+1:])
		fields[k] = v
	}
	return fields
}

func applyFields(f map[string]string, vals map[string]any) {
	setFloat := func(key, outKey string, scale float64, prec int) {
		raw, ok := f[key]
		if !ok || raw == "" || raw == "---" {
			return
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
		if err != nil {
			return
		}
		vals[outKey] = roundTo(v*scale, prec)
	}
	setInt := func(key, outKey string) {
		raw, ok := f[key]
		if !ok || raw == "" || raw == "---" {
			return
		}
		v, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return
		}
		vals[outKey] = v
	}

	setFloat("V", "battery_voltage", 0.001, 3)
	setFloat("VS", "aux_voltage", 0.001, 3)
	setFloat("VM", "midpoint_voltage", 0.001, 3)
	setFloat("DM", "midpoint_deviation", 0.1, 1)
	setFloat("I", "battery_current", 0.001, 3)
	setInt("P", "battery_power")
	setFloat("CE", "consumed_ah", 0.001, 2)
	setFloat("SOC", "battery_soc", 0.1, 1)
	setFloat("T", "battery_temperature", 1, 1)

	if ttgRaw, ok := f["TTG"]; ok && ttgRaw != "" && ttgRaw != "---" {
		if ttg, err := strconv.Atoi(strings.TrimSpace(ttgRaw)); err == nil && ttg >= 0 {
			vals["time_to_go"] = ttg
		}
	}

	if alarm, ok := f["Alarm"]; ok {
		vals["alarm_active"] = strings.EqualFold(strings.TrimSpace(alarm), "ON")
	}
	if arRaw, ok := f["AR"]; ok {
		if ar, err := strconv.Atoi(strings.TrimSpace(arRaw)); err == nil {
			vals["alarm_reason"] = decodeAlarmReason(ar)
		}
	}

	// History fields (H1..H18)
	setFloat("H1", "deepest_discharge", 0.001, 2)
	setFloat("H2", "last_discharge", 0.001, 2)
	setInt("H4", "cycle_count")
	setInt("H5", "full_discharges")
	setFloat("H6", "cumulative_ah_drawn", 0.001, 1)
	setFloat("H7", "min_battery_voltage", 0.001, 3)
	setFloat("H8", "max_battery_voltage", 0.001, 3)
	setFloat("H17", "discharged_energy", 0.01, 2)
	setFloat("H18", "charged_energy", 0.01, 2)
}

func decodeAlarmReason(mask int) string {
	if mask == 0 {
		return "None"
	}
	bits := []struct {
		bit  int
		name string
	}{
		{1 << 0, "Low Voltage"},
		{1 << 1, "High Voltage"},
		{1 << 2, "Low SOC"},
		{1 << 3, "Low Starter Voltage"},
		{1 << 4, "High Starter Voltage"},
		{1 << 5, "Low Temperature"},
		{1 << 6, "High Temperature"},
		{1 << 7, "Mid Voltage"},
		{1 << 8, "Overload"},
		{1 << 9, "DC Ripple"},
		{1 << 10, "Low V AC Out"},
		{1 << 11, "High V AC Out"},
	}
	var out []string
	for _, b := range bits {
		if mask&b.bit != 0 {
			out = append(out, b.name)
		}
	}
	if len(out) == 0 {
		return fmt.Sprintf("Code %d", mask)
	}
	return strings.Join(out, ", ")
}

func formatFW(fw string) string {
	fw = strings.TrimSpace(fw)
	if len(fw) == 4 {
		major := strings.TrimLeft(fw[:2], "0")
		if major == "" {
			major = "0"
		}
		return "v" + major + "." + fw[2:]
	}
	return fw
}

func isTimeoutErr(err error) bool {
	type timeouter interface{ Timeout() bool }
	if te, ok := err.(timeouter); ok && te.Timeout() {
		return true
	}
	return false
}

func roundTo(v float64, prec int) float64 {
	pow := math.Pow(10, float64(prec))
	return math.Round(v*pow) / pow
}

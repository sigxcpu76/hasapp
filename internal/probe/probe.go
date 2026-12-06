package probe

import (
	"context"
	"log/slog"
	"time"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/transport/modbus"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

// Match describes a hardware device identified on a local serial or USB-HID port.
type Match struct {
	Port           string               `json:"port"`
	ConnectionType model.ConnectionType `json:"connection_type"`
	DriverID       string               `json:"driver_id"`
	DriverName     string               `json:"driver_name"`
	Category       model.DeviceCategory `json:"category"`
	BaudRate       int                  `json:"baud_rate,omitempty"`
	SlaveID        uint8                `json:"slave_id,omitempty"`
	Info           model.DeviceInfo     `json:"info"`
}

type candidate struct {
	driverID string
	connType model.ConnectionType
	baud     int
	slaveID  uint8
}

// Prober actively tests local serial/USB-HID ports against registered drivers.
type Prober struct {
	registry *driver.Registry
	logger   *slog.Logger
	timeout  time.Duration
}

// New creates a Prober with a fast per-candidate I/O timeout.
func New(registry *driver.Registry, logger *slog.Logger) *Prober {
	return &Prober{
		registry: registry,
		logger:   logger,
		timeout:  800 * time.Millisecond,
	}
}

// ProbeAll scans all discovered local ports that are not currently busy, skipping non-solar HID devices.
func (p *Prober) ProbeAll(ctx context.Context, busyCanonPaths map[string]bool) []Match {
	ports := serial.DiscoverPorts()
	var matches []Match
	for _, port := range ports {
		if ctx.Err() != nil {
			break
		}
		canon := serial.CanonicalPath(port.Path)
		if busyCanonPaths[canon] {
			continue
		}
		// Never probe arbitrary USB-HID devices (keyboards/mice) during full scans;
		// only auto-probe known Voltronic/Cypress USB-HID adapters (0665:5161).
		if port.Kind == "hidraw" && (port.VendorID != "0665" || port.ProductID != "5161") {
			continue
		}
		if m, ok := p.ProbePort(ctx, port); ok {
			matches = append(matches, m)
		}
	}
	return matches
}

// ProbePort tests a single port against applicable drivers and returns the first valid match.
func (p *Prober) ProbePort(ctx context.Context, port serial.PortInfo) (Match, bool) {
	cands := candidatesForPort(port)
	for _, cand := range cands {
		if ctx.Err() != nil {
			return Match{}, false
		}
		meta, ok := p.registry.Get(cand.driverID)
		if !ok {
			continue
		}

		cfg := model.DeviceConfig{
			ID:      "probe_tmp",
			Name:    "probe",
			Driver:  cand.driverID,
			Enabled: true,
			Connection: model.ConnectionConfig{
				Type:      cand.connType,
				Address:   port.Path,
				BaudRate:  cand.baud,
				SlaveID:   cand.slaveID,
				TimeoutMs: int(p.timeout.Milliseconds()),
			},
		}

		drv, err := p.registry.New(cfg)
		if err != nil {
			continue
		}

		probeCtx, cancel := context.WithTimeout(ctx, p.timeout*2)
		info, err := drv.Connect(probeCtx)
		_ = drv.Close()
		cancel()

		if err != nil {
			continue
		}

		// Distinguish Deye 1-phase vs 3-phase via holding register 0 (device type).
		driverID := cand.driverID
		if driverID == "deye_1p" {
			if isDeyeThreePhase(ctx, cfg.Connection) {
				driverID = "deye_3p"
				if m3, ok := p.registry.Get("deye_3p"); ok {
					meta = m3
				}
			}
		}

		if p.logger != nil {
			p.logger.Info("autodetected device",
				"port", port.Path, "driver", driverID,
				"manufacturer", info.Manufacturer, "serial", info.SerialNumber)
		}

		return Match{
			Port:           port.Path,
			ConnectionType: cand.connType,
			DriverID:       driverID,
			DriverName:     meta.Name,
			Category:       meta.Category,
			BaudRate:       cand.baud,
			SlaveID:        cand.slaveID,
			Info:           info,
		}, true
	}
	return Match{}, false
}

func candidatesForPort(port serial.PortInfo) []candidate {
	if port.Kind == "hidraw" {
		return []candidate{
			{driverID: "voltronic_pi30", connType: model.ConnHIDRaw},
			{driverID: "voltronic_pi18", connType: model.ConnHIDRaw},
			{driverID: "voltronic_pi17", connType: model.ConnHIDRaw},
		}
	}
	return []candidate{
		// 9600 baud Modbus & BMS protocols
		{driverID: "deye_1p", connType: model.ConnSerial, baud: 9600, slaveID: 1},
		{driverID: "growatt_sph", connType: model.ConnSerial, baud: 9600, slaveID: 1},
		{driverID: "goodwe_et", connType: model.ConnSerial, baud: 9600, slaveID: 247},
		{driverID: "sofar_hyd", connType: model.ConnSerial, baud: 9600, slaveID: 1},
		{driverID: "pylontech_rs485", connType: model.ConnSerial, baud: 9600, slaveID: 2},
		{driverID: "daly_uart", connType: model.ConnSerial, baud: 9600, slaveID: 0x40},
		// 2400 baud Voltronic protocols
		{driverID: "voltronic_pi30", connType: model.ConnSerial, baud: 2400},
		{driverID: "voltronic_pi18", connType: model.ConnSerial, baud: 2400},
		{driverID: "voltronic_pi17", connType: model.ConnSerial, baud: 2400},
		// 19200 baud Seplos BMS & Victron VE.Direct (SmartShunt / BMV / MPPT)
		{driverID: "victron_vedirect", connType: model.ConnSerial, baud: 19200},
		{driverID: "seplos_rs485", connType: model.ConnSerial, baud: 19200, slaveID: 0},
		// 115200 baud JK BMS, Pylontech Console, and high-speed Pylontech RS485
		{driverID: "pylontech_console", connType: model.ConnSerial, baud: 115200},
		{driverID: "jkbms_rs485", connType: model.ConnSerial, baud: 115200},
		{driverID: "pylontech_rs485", connType: model.ConnSerial, baud: 115200, slaveID: 2},
	}
}

func isDeyeThreePhase(ctx context.Context, conn model.ConnectionConfig) bool {
	c, err := modbus.NewClient(conn, 9600)
	if err != nil {
		return false
	}
	defer c.Close()
	rCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
	defer cancel()
	regs, err := c.ReadHoldingRegisters(rCtx, conn.EffectiveSlaveID(1), 0, 1)
	if err != nil || len(regs) == 0 {
		return false
	}
	// Official Deye reg 000: 0x0300 = 1-phase hybrid, 0x0500 = 3-phase LV hybrid, 0x0600 = 3-phase HV hybrid.
	hi := regs[0] >> 8
	return hi == 5 || hi == 6 || regs[0] == 5 || regs[0] == 6
}

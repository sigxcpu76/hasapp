package serial

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	gserial "go.bug.st/serial"

	"github.com/sigxcpu/hasapp/internal/model"
)

// PortInfo describes a detected local serial or USB-HID interface with optional USB metadata.
type PortInfo struct {
	Path             string   `json:"path"`
	RealPath         string   `json:"real_path,omitempty"`
	Label            string   `json:"label"`
	Kind             string   `json:"kind"` // "serial" or "hidraw"
	VendorID         string   `json:"vendor_id,omitempty"`
	ProductID        string   `json:"product_id,omitempty"`
	Manufacturer     string   `json:"manufacturer,omitempty"`
	Product          string   `json:"product,omitempty"`
	USBSerial        string   `json:"usb_serial,omitempty"`
	AdapterHint      string   `json:"adapter_hint,omitempty"`
	SuggestedDrivers []string `json:"suggested_drivers,omitempty"`
}

// DiscoverPorts enumerates stable /dev/serial/by-id symlinks, standard serial ports, and hidraw devices,
// enriching each entry with Linux sysfs USB metadata when available.
func DiscoverPorts() []PortInfo {
	seen := make(map[string]struct{})
	var out []PortInfo

	// Prefer /dev/serial/by-id/* for stable device paths across reboots.
	if entries, err := os.ReadDir("/dev/serial/by-id"); err == nil {
		for _, e := range entries {
			full := filepath.Join("/dev/serial/by-id", e.Name())
			target, _ := filepath.EvalSymlinks(full)
			info := PortInfo{
				Path:     full,
				RealPath: target,
				Label:    e.Name(),
				Kind:     "serial",
			}
			if target != "" {
				enrichFromSysfs(&info, "tty", filepath.Base(target))
				info.Label = formatPortLabel(info, e.Name(), filepath.Base(target))
			}
			out = append(out, info)
			seen[full] = struct{}{}
			if target != "" {
				seen[target] = struct{}{}
			}
		}
	}

	if ports, err := gserial.GetPortsList(); err == nil {
		sort.Strings(ports)
		for _, p := range ports {
			if _, ok := seen[p]; ok {
				continue
			}
			info := PortInfo{
				Path:     p,
				RealPath: p,
				Label:    p,
				Kind:     "serial",
			}
			enrichFromSysfs(&info, "tty", filepath.Base(p))
			info.Label = formatPortLabel(info, p, "")
			out = append(out, info)
			seen[p] = struct{}{}
		}
	}

	if hidraws, err := filepath.Glob("/dev/hidraw*"); err == nil {
		sort.Strings(hidraws)
		for _, h := range hidraws {
			info := PortInfo{
				Path:     h,
				RealPath: h,
				Label:    h + " (USB-HID)",
				Kind:     "hidraw",
			}
			enrichFromSysfs(&info, "hidraw", filepath.Base(h))
			info.Label = formatPortLabel(info, h, "USB-HID")
			out = append(out, info)
		}
	}

	return out
}

// enrichFromSysfs walks up from /sys/class/<class>/<devName>/device to locate USB idVendor/idProduct.
func enrichFromSysfs(info *PortInfo, class, devName string) {
	devLink := filepath.Join("/sys/class", class, devName, "device")
	cur, err := filepath.EvalSymlinks(devLink)
	if err != nil {
		return
	}
	for range 6 {
		vid := readTrimmed(filepath.Join(cur, "idVendor"))
		pid := readTrimmed(filepath.Join(cur, "idProduct"))
		if vid != "" && pid != "" {
			info.VendorID = strings.ToLower(vid)
			info.ProductID = strings.ToLower(pid)
			info.Manufacturer = readTrimmed(filepath.Join(cur, "manufacturer"))
			info.Product = readTrimmed(filepath.Join(cur, "product"))
			info.USBSerial = readTrimmed(filepath.Join(cur, "serial"))
			applyUSBHints(info)
			return
		}
		parent := filepath.Dir(cur)
		if parent == cur || parent == "/sys" || parent == "/" {
			break
		}
		cur = parent
	}
}

func applyUSBHints(info *PortInfo) {
	key := info.VendorID + ":" + info.ProductID
	switch key {
	case "0665:5161":
		info.AdapterHint = "Voltronic / Axpert / MPP Solar USB-HID"
		info.SuggestedDrivers = []string{"voltronic_pi30", "voltronic_pi18", "voltronic_pi17"}
	case "0403:6001", "0403:6010", "0403:6015":
		info.AdapterHint = "FTDI USB-Serial / RS485"
	case "1a86:7523", "1a86:55d4":
		info.AdapterHint = "CH340/CH9102 USB-Serial / RS485"
	case "10c4:ea60":
		info.AdapterHint = "Silicon Labs CP210x USB-Serial"
	case "067b:2303", "067b:23a3":
		info.AdapterHint = "Prolific PL2303 USB-Serial"
	}
}

func formatPortLabel(info PortInfo, base, suffix string) string {
	var parts []string
	parts = append(parts, base)
	if suffix != "" {
		parts = append(parts, "("+suffix+")")
	}
	if info.AdapterHint != "" {
		parts = append(parts, "—", info.AdapterHint)
	} else if info.Product != "" {
		parts = append(parts, "—", info.Product)
	}
	return strings.Join(parts, " ")
}

func readTrimmed(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// CanonicalPath resolves symlinks to a stable physical device path for comparison and locking.
func CanonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil && resolved != "" {
		return resolved
	}
	return path
}

// Open opens a serial port using ConnectionConfig parameters.
func Open(cfg model.ConnectionConfig, defaultBaud int) (gserial.Port, error) {
	mode := &gserial.Mode{
		BaudRate: cfg.EffectiveBaud(defaultBaud),
		DataBits: cfg.DataBits,
		Parity:   parseParity(cfg.Parity),
		StopBits: parseStopBits(cfg.StopBits),
	}
	if mode.DataBits == 0 {
		mode.DataBits = 8
	}
	port, err := gserial.Open(cfg.Address, mode)
	if err != nil {
		return nil, fmt.Errorf("open serial %s: %w", cfg.Address, err)
	}
	if err := port.SetReadTimeout(cfg.Timeout()); err != nil {
		_ = port.Close()
		return nil, fmt.Errorf("set serial timeout %s: %w", cfg.Address, err)
	}
	return port, nil
}

func parseParity(p string) gserial.Parity {
	switch strings.ToUpper(strings.TrimSpace(p)) {
	case "E", "EVEN":
		return gserial.EvenParity
	case "O", "ODD":
		return gserial.OddParity
	case "M", "MARK":
		return gserial.MarkParity
	case "S", "SPACE":
		return gserial.SpaceParity
	default:
		return gserial.NoParity
	}
}

func parseStopBits(s int) gserial.StopBits {
	switch s {
	case 2:
		return gserial.TwoStopBits
	default:
		return gserial.OneStopBit
	}
}

// BusLocker provides per-physical-port mutexes so multiple devices sharing an
// RS485 adapter never interleave frames on the wire.
type BusLocker struct {
	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

// DefaultBusLocker is the process-wide serial bus lock registry.
var DefaultBusLocker = &BusLocker{
	locks: make(map[string]*sync.Mutex),
}

// Lock returns the mutex for the canonical path of the given serial device.
func (b *BusLocker) Lock(path string) *sync.Mutex {
	canon := CanonicalPath(path)
	b.mu.Lock()
	defer b.mu.Unlock()
	m, ok := b.locks[canon]
	if !ok {
		m = &sync.Mutex{}
		b.locks[canon] = m
	}
	return m
}

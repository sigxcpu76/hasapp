package model

import (
	"fmt"
	"regexp"
	"time"
)

// DeviceCategory classifies a monitored solar device.
type DeviceCategory string

const (
	CategoryInverter DeviceCategory = "inverter"
	CategoryBattery  DeviceCategory = "battery"
)

// ConnectionType identifies the physical or network transport.
type ConnectionType string

const (
	ConnSerial ConnectionType = "serial"
	ConnTCP    ConnectionType = "tcp"
	ConnHIDRaw ConnectionType = "hidraw"
)

// ConnectionConfig describes how to reach a physical device.
type ConnectionConfig struct {
	Type      ConnectionType `yaml:"type" json:"type"`
	Address   string         `yaml:"address" json:"address"`
	BaudRate  int            `yaml:"baud_rate,omitempty" json:"baud_rate,omitempty"`
	DataBits  int            `yaml:"data_bits,omitempty" json:"data_bits,omitempty"`
	Parity    string         `yaml:"parity,omitempty" json:"parity,omitempty"`
	StopBits  int            `yaml:"stop_bits,omitempty" json:"stop_bits,omitempty"`
	SlaveID   uint8          `yaml:"slave_id,omitempty" json:"slave_id,omitempty"`
	TimeoutMs int            `yaml:"timeout_ms,omitempty" json:"timeout_ms,omitempty"`
}

// Timeout returns the configured I/O timeout, defaulting to 1500ms.
func (c ConnectionConfig) Timeout() time.Duration {
	if c.TimeoutMs <= 0 {
		return 1500 * time.Millisecond
	}
	return time.Duration(c.TimeoutMs) * time.Millisecond
}

// EffectiveBaud returns the configured baud rate or the provided default.
func (c ConnectionConfig) EffectiveBaud(def int) int {
	if c.BaudRate > 0 {
		return c.BaudRate
	}
	return def
}

// EffectiveSlaveID returns the configured Modbus/RS485 address or the default.
func (c ConnectionConfig) EffectiveSlaveID(def uint8) uint8 {
	if c.SlaveID > 0 {
		return c.SlaveID
	}
	return def
}

// DeviceConfig is the persisted user configuration for one inverter or battery.
type DeviceConfig struct {
	ID              string           `yaml:"id" json:"id"`
	Name            string           `yaml:"name" json:"name"`
	Driver          string           `yaml:"driver" json:"driver"`
	Enabled         bool             `yaml:"enabled" json:"enabled"`
	Connection      ConnectionConfig `yaml:"connection" json:"connection"`
	PollIntervalSec int              `yaml:"poll_interval_sec,omitempty" json:"poll_interval_sec,omitempty"`
	Options         map[string]any   `yaml:"options,omitempty" json:"options,omitempty"`
}

var validIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

// Validate checks that a DeviceConfig has required, well-formed fields.
func (d DeviceConfig) Validate() error {
	if !validIDRe.MatchString(d.ID) {
		return fmt.Errorf("invalid device id %q: must match %s", d.ID, validIDRe.String())
	}
	if d.Name == "" {
		return fmt.Errorf("device %q: name is required", d.ID)
	}
	if d.Driver == "" {
		return fmt.Errorf("device %q: driver is required", d.ID)
	}
	if d.Connection.Address == "" {
		return fmt.Errorf("device %q: connection address is required", d.ID)
	}
	switch d.Connection.Type {
	case ConnSerial, ConnTCP, ConnHIDRaw:
	default:
		return fmt.Errorf("device %q: unsupported connection type %q", d.ID, d.Connection.Type)
	}
	return nil
}

// PollInterval returns the polling cadence, defaulting to 5 seconds.
func (d DeviceConfig) PollInterval() time.Duration {
	if d.PollIntervalSec <= 0 {
		return 5 * time.Second
	}
	return time.Duration(d.PollIntervalSec) * time.Second
}

// DeviceInfo holds static identity metadata read from the hardware.
type DeviceInfo struct {
	Manufacturer    string `json:"manufacturer"`
	Model           string `json:"model"`
	SerialNumber    string `json:"serial_number,omitempty"`
	FirmwareVersion string `json:"firmware_version,omitempty"`
}

// Component is a Home Assistant MQTT Discovery component type.
type Component string

const (
	ComponentSensor       Component = "sensor"
	ComponentBinarySensor Component = "binary_sensor"
	ComponentNumber       Component = "number"
	ComponentSelect       Component = "select"
	ComponentSwitch       Component = "switch"
	ComponentText         Component = "text"
	ComponentButton       Component = "button"
)

// Entity describes a telemetry sensor or writable control exposed by a driver.
type Entity struct {
	ID             string    `json:"id"`
	Name           string    `json:"name"`
	Component      Component `json:"component"`
	DeviceClass    string    `json:"device_class,omitempty"`
	StateClass     string    `json:"state_class,omitempty"`
	Unit           string    `json:"unit,omitempty"`
	EntityCategory string    `json:"entity_category,omitempty"`
	Icon           string    `json:"icon,omitempty"`
	Precision      *int      `json:"precision,omitempty"`

	// Control metadata when Writable is true.
	Writable        bool     `json:"writable,omitempty"`
	Section         string   `json:"section,omitempty"`
	Description     string   `json:"description,omitempty"`
	RequiresConfirm bool     `json:"requires_confirm,omitempty"`
	Min             float64  `json:"min,omitempty"`
	Max             float64  `json:"max,omitempty"`
	Step            float64  `json:"step,omitempty"`
	Options         []string `json:"options,omitempty"`
	Pattern         string   `json:"pattern,omitempty"`
}

// SubDevice represents a child HA device linked via via_device (e.g. stacked battery packs).
type SubDevice struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Info     DeviceInfo `json:"info"`
	Entities []Entity   `json:"entities"`
}

// IntPtr returns a pointer to v for optional integer fields like Precision.
func IntPtr(v int) *int { return &v }

// Reading is a single polled snapshot of values keyed by Entity.ID.
type Reading struct {
	Timestamp time.Time      `json:"timestamp"`
	Values    map[string]any `json:"values"`
}

// DeviceSnapshot represents the live runtime state of a configured device.
type DeviceSnapshot struct {
	Config     DeviceConfig   `json:"config"`
	Info       DeviceInfo     `json:"info"`
	Online     bool           `json:"online"`
	LastPoll   time.Time      `json:"last_poll,omitempty"`
	LastError  string         `json:"last_error,omitempty"`
	Values     map[string]any `json:"values"`
	Entities   []Entity       `json:"entities"`
	SubDevices []SubDevice    `json:"sub_devices,omitempty"`
}

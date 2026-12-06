package driver

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"github.com/sigxcpu/hasapp/internal/model"
)

// Metadata describes a registered hardware driver for UI discovery and validation.
type Metadata struct {
	ID                   string                 `json:"id"`
	Name                 string                 `json:"name"`
	Manufacturer         string                 `json:"manufacturer"`
	Category             model.DeviceCategory   `json:"category"`
	Description          string                 `json:"description"`
	SupportedConnections []model.ConnectionType `json:"supported_connections"`
	DefaultBaud          int                    `json:"default_baud,omitempty"`
	DefaultSlaveID       uint8                  `json:"default_slave_id,omitempty"`
}

// Driver is the runtime contract implemented by every inverter and BMS driver.
type Driver interface {
	Metadata() Metadata
	Entities() []model.Entity
	Connect(ctx context.Context) (model.DeviceInfo, error)
	Poll(ctx context.Context) (model.Reading, error)
	Write(ctx context.Context, entityID string, value any) error
	Close() error
}

// SubDeviceProvider is an optional interface for drivers that expose dynamic child
// Home Assistant devices (e.g. individual stacked Pylontech battery packs via via_device).
type SubDeviceProvider interface {
	SubDevices() []model.SubDevice
}

// RawCommander is an optional interface for drivers supporting raw protocol command passthrough.
type RawCommander interface {
	RawCommand(ctx context.Context, cmd string) (string, error)
}

// Factory constructs a configured Driver instance.
type Factory func(cfg model.DeviceConfig) (Driver, error)

type entry struct {
	meta    Metadata
	factory Factory
}

// Registry stores all compiled-in hardware drivers.
type Registry struct {
	mu      sync.RWMutex
	entries map[string]entry
}

// DefaultRegistry is the global registry populated by driver init() functions.
var DefaultRegistry = NewRegistry()

// NewRegistry creates an empty driver registry.
func NewRegistry() *Registry {
	return &Registry{
		entries: make(map[string]entry),
	}
}

// Register adds a driver to the registry. Panics on duplicate IDs at startup.
func (r *Registry) Register(meta Metadata, factory Factory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.entries[meta.ID]; exists {
		panic(fmt.Sprintf("duplicate driver registration: %s", meta.ID))
	}
	r.entries[meta.ID] = entry{meta: meta, factory: factory}
}

// List returns metadata for all registered drivers sorted by ID.
func (r *Registry) List() []Metadata {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Metadata, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, e.meta)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Get returns metadata for a driver by ID.
func (r *Registry) Get(id string) (Metadata, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[id]
	return e.meta, ok
}

// New instantiates the driver referenced by cfg.Driver.
func (r *Registry) New(cfg model.DeviceConfig) (Driver, error) {
	r.mu.RLock()
	e, ok := r.entries[cfg.Driver]
	r.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown driver %q", cfg.Driver)
	}
	return e.factory(cfg)
}

// Register is a convenience wrapper around DefaultRegistry.Register.
func Register(meta Metadata, factory Factory) {
	DefaultRegistry.Register(meta, factory)
}

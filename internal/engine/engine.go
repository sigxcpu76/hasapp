package engine

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/model"
)

// EventType identifies a state transition emitted by the Engine.
type EventType string

const (
	EventSnapshot EventType = "snapshot"
	EventRemoved  EventType = "removed"
)

// Event is broadcast to subscribers (MQTT bridge, SSE web clients) on device updates.
type Event struct {
	Type     EventType
	DeviceID string
	Snapshot model.DeviceSnapshot
}

type writeCmd struct {
	entityID string
	value    any
	resp     chan error
}

type rawCmd struct {
	cmd  string
	resp chan rawResult
}

type rawResult struct {
	out string
	err error
}

type worker struct {
	cfg      model.DeviceConfig
	drv      driver.Driver
	cancel   context.CancelFunc
	done     chan struct{}
	cmdCh    chan writeCmd
	rawCh    chan rawCmd
	pollCh   chan chan error
	mu       sync.RWMutex
	snapshot model.DeviceSnapshot
}

// Engine supervises all configured devices, polling them and serializing write commands.
type Engine struct {
	registry *driver.Registry
	logger   *slog.Logger

	mu      sync.RWMutex
	ctx     context.Context
	cancel  context.CancelFunc
	workers map[string]*worker

	subMu sync.RWMutex
	subs  map[chan Event]struct{}
}

// New creates a new device supervisor Engine.
func New(registry *driver.Registry, logger *slog.Logger) *Engine {
	return &Engine{
		registry: registry,
		logger:   logger,
		workers:  make(map[string]*worker),
		subs:     make(map[chan Event]struct{}),
	}
}

// Start initializes the engine lifecycle context and spawns workers for initial devices.
func (e *Engine) Start(ctx context.Context, devices []model.DeviceConfig) error {
	e.mu.Lock()
	e.ctx, e.cancel = context.WithCancel(ctx)
	e.mu.Unlock()

	for _, cfg := range devices {
		if err := e.UpsertDevice(cfg); err != nil {
			e.logger.Error("failed to start device", "device", cfg.ID, "error", err)
		}
	}
	return nil
}

// Stop cancels all device workers and waits for them to close transports cleanly.
func (e *Engine) Stop() {
	e.mu.Lock()
	if e.cancel != nil {
		e.cancel()
	}
	workers := make([]*worker, 0, len(e.workers))
	for _, w := range e.workers {
		workers = append(workers, w)
	}
	e.workers = make(map[string]*worker)
	e.mu.Unlock()

	for _, w := range workers {
		w.cancel()
		<-w.done
	}
}

// Subscribe returns a channel receiving live device events and an unsubscribe function.
func (e *Engine) Subscribe(buf int) (<-chan Event, func()) {
	if buf <= 0 {
		buf = 64
	}
	ch := make(chan Event, buf)
	e.subMu.Lock()
	e.subs[ch] = struct{}{}
	e.subMu.Unlock()

	return ch, func() {
		e.subMu.Lock()
		delete(e.subs, ch)
		e.subMu.Unlock()
	}
}

func (e *Engine) emit(ev Event) {
	e.subMu.RLock()
	defer e.subMu.RUnlock()
	for ch := range e.subs {
		select {
		case ch <- ev:
		default:
			// Drop oldest-style overflow for slow SSE clients; MQTT uses generous buffer.
		}
	}
}

// UpsertDevice starts or restarts a device worker with the given configuration.
func (e *Engine) UpsertDevice(cfg model.DeviceConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	drv, err := e.registry.New(cfg)
	if err != nil {
		return err
	}

	e.mu.Lock()
	old, hadOld := e.workers[cfg.ID]
	parentCtx := e.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	wCtx, wCancel := context.WithCancel(parentCtx)
	w := &worker{
		cfg:    cfg,
		drv:    drv,
		cancel: wCancel,
		done:   make(chan struct{}),
		cmdCh:  make(chan writeCmd, 16),
		rawCh:  make(chan rawCmd, 8),
		pollCh: make(chan chan error, 4),
		snapshot: model.DeviceSnapshot{
			Config:   cfg,
			Entities: drv.Entities(),
			Values:   make(map[string]any),
		},
	}
	e.workers[cfg.ID] = w
	e.mu.Unlock()

	if hadOld {
		old.cancel()
		<-old.done
	}

	go e.runWorker(wCtx, w)
	e.emit(Event{Type: EventSnapshot, DeviceID: cfg.ID, Snapshot: w.getSnapshot()})
	return nil
}

// RemoveDevice stops a device worker and notifies subscribers.
func (e *Engine) RemoveDevice(id string) {
	e.mu.Lock()
	w, ok := e.workers[id]
	if ok {
		delete(e.workers, id)
	}
	e.mu.Unlock()

	if ok {
		snap := w.getSnapshot()
		w.cancel()
		<-w.done
		e.emit(Event{Type: EventRemoved, DeviceID: id, Snapshot: snap})
	}
}

// ListSnapshots returns live snapshots of all configured devices sorted by ID.
func (e *Engine) ListSnapshots() []model.DeviceSnapshot {
	e.mu.RLock()
	workers := make([]*worker, 0, len(e.workers))
	for _, w := range e.workers {
		workers = append(workers, w)
	}
	e.mu.RUnlock()

	out := make([]model.DeviceSnapshot, 0, len(workers))
	for _, w := range workers {
		out = append(out, w.getSnapshot())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Config.ID < out[j].Config.ID })
	return out
}

// GetSnapshot returns the current snapshot for a single device.
func (e *Engine) GetSnapshot(id string) (model.DeviceSnapshot, bool) {
	e.mu.RLock()
	w, ok := e.workers[id]
	e.mu.RUnlock()
	if !ok {
		return model.DeviceSnapshot{}, false
	}
	return w.getSnapshot(), true
}

// ForcePoll triggers an immediate poll on the target device worker.
func (e *Engine) ForcePoll(ctx context.Context, deviceID string) error {
	e.mu.RLock()
	w, ok := e.workers[deviceID]
	e.mu.RUnlock()
	if !ok {
		return fmt.Errorf("device %q not found", deviceID)
	}
	if !w.cfg.Enabled {
		return fmt.Errorf("device %q is disabled", deviceID)
	}
	resp := make(chan error, 1)
	select {
	case w.pollCh <- resp:
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return fmt.Errorf("device %q stopped", deviceID)
	}
	select {
	case err := <-resp:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return fmt.Errorf("device %q stopped", deviceID)
	}
}

// RawCommand sends a raw protocol command to a driver implementing driver.RawCommander.
func (e *Engine) RawCommand(ctx context.Context, deviceID, cmd string) (string, error) {
	e.mu.RLock()
	w, ok := e.workers[deviceID]
	e.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("device %q not found", deviceID)
	}
	if !w.cfg.Enabled {
		return "", fmt.Errorf("device %q is disabled", deviceID)
	}
	rc := rawCmd{cmd: cmd, resp: make(chan rawResult, 1)}
	select {
	case w.rawCh <- rc:
	case <-ctx.Done():
		return "", ctx.Err()
	case <-w.done:
		return "", fmt.Errorf("device %q stopped", deviceID)
	}
	select {
	case r := <-rc.resp:
		return r.out, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	case <-w.done:
		return "", fmt.Errorf("device %q stopped", deviceID)
	}
}

// Write dispatches a validated setting write to the target device worker.
func (e *Engine) Write(ctx context.Context, deviceID, entityID string, value any) error {
	e.mu.RLock()
	w, ok := e.workers[deviceID]
	e.mu.RUnlock()
	if !ok {
		return fmt.Errorf("device %q not found", deviceID)
	}
	if !w.cfg.Enabled {
		return fmt.Errorf("device %q is disabled", deviceID)
	}

	cmd := writeCmd{
		entityID: entityID,
		value:    value,
		resp:     make(chan error, 1),
	}
	select {
	case w.cmdCh <- cmd:
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return fmt.Errorf("device %q stopped", deviceID)
	}

	select {
	case err := <-cmd.resp:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return fmt.Errorf("device %q stopped", deviceID)
	}
}

func (w *worker) getSnapshot() model.DeviceSnapshot {
	w.mu.RLock()
	defer w.mu.RUnlock()
	cp := w.snapshot
	cp.Values = maps.Clone(w.snapshot.Values)
	return cp
}

func (e *Engine) runWorker(ctx context.Context, w *worker) {
	defer close(w.done)
	defer func() {
		_ = w.drv.Close()
	}()

	log := e.logger.With("device", w.cfg.ID, "driver", w.cfg.Driver)
	if !w.cfg.Enabled {
		log.Info("device disabled; idle")
		<-ctx.Done()
		return
	}

	backoff := 2 * time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}

		// Connect / probe phase.
		info, err := w.drv.Connect(ctx)
		if err != nil {
			log.Warn("device connect failed", "error", err, "retry_in", backoff)
			w.mu.Lock()
			w.snapshot.Online = false
			w.snapshot.LastError = err.Error()
			w.mu.Unlock()
			e.emit(Event{Type: EventSnapshot, DeviceID: w.cfg.ID, Snapshot: w.getSnapshot()})

			if !sleepCtx(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		backoff = 2 * time.Second
		log.Info("device connected", "manufacturer", info.Manufacturer, "model", info.Model, "serial", info.SerialNumber)
		w.mu.Lock()
		w.snapshot.Info = info
		w.snapshot.Online = true
		w.snapshot.LastError = ""
		w.mu.Unlock()

		// Immediate initial poll, then steady cadence.
		consecutiveErrs := 0
		pollOnce := func() bool {
			reading, err := w.drv.Poll(ctx)
			if err != nil {
				consecutiveErrs++
				log.Warn("poll failed", "error", err, "consecutive", consecutiveErrs)
				w.mu.Lock()
				w.snapshot.LastError = err.Error()
				if consecutiveErrs >= 3 {
					w.snapshot.Online = false
				}
				w.mu.Unlock()
				e.emit(Event{Type: EventSnapshot, DeviceID: w.cfg.ID, Snapshot: w.getSnapshot()})
				return consecutiveErrs < 3
			}
			consecutiveErrs = 0
			w.mu.Lock()
			w.snapshot.Online = true
			w.snapshot.LastPoll = reading.Timestamp
			w.snapshot.LastError = ""
			w.snapshot.Values = reading.Values
			if sdp, ok := w.drv.(driver.SubDeviceProvider); ok {
				w.snapshot.SubDevices = sdp.SubDevices()
			}
			w.mu.Unlock()
			e.emit(Event{Type: EventSnapshot, DeviceID: w.cfg.ID, Snapshot: w.getSnapshot()})
			return true
		}

		if !pollOnce() {
			_ = w.drv.Close()
			continue
		}

		ticker := time.NewTicker(w.cfg.PollInterval())
		connected := true
		for connected {
			select {
			case <-ctx.Done():
				ticker.Stop()
				return
			case cmd := <-w.cmdCh:
				err := w.drv.Write(ctx, cmd.entityID, cmd.value)
				if err != nil {
					log.Warn("write failed", "entity", cmd.entityID, "value", cmd.value, "error", err)
				} else {
					log.Info("wrote setting", "entity", cmd.entityID, "value", cmd.value)
					// Re-poll immediately so Home Assistant & UI reflect the new state.
					pollOnce()
				}
				cmd.resp <- err
			case rc := <-w.rawCh:
				if rawDrv, ok := w.drv.(driver.RawCommander); ok {
					out, err := rawDrv.RawCommand(ctx, rc.cmd)
					rc.resp <- rawResult{out: out, err: err}
				} else {
					rc.resp <- rawResult{err: fmt.Errorf("driver %q does not support raw commands", w.cfg.Driver)}
				}
			case resp := <-w.pollCh:
				if !pollOnce() {
					connected = false
					resp <- fmt.Errorf("poll failed: %s", w.getSnapshot().LastError)
				} else {
					resp <- nil
				}
			case <-ticker.C:
				if !pollOnce() {
					connected = false
				}
			}
		}
		ticker.Stop()
		_ = w.drv.Close()
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

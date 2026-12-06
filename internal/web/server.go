package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/sigxcpu/hasapp/internal/config"
	"github.com/sigxcpu/hasapp/internal/driver"
	"github.com/sigxcpu/hasapp/internal/engine"
	"github.com/sigxcpu/hasapp/internal/model"
	"github.com/sigxcpu/hasapp/internal/probe"
	"github.com/sigxcpu/hasapp/internal/transport/serial"
)

//go:embed ui/*
var uiFS embed.FS

// MQTTStatus reports broker connectivity for the Ingress dashboard.
type MQTTStatus interface {
	Connected() bool
}

// Server serves the Home Assistant Ingress UI and JSON/SSE API.
type Server struct {
	addr        string
	mqttHost    string
	topicPrefix string
	mqtt        MQTTStatus
	store       *config.DeviceStore
	eng         *engine.Engine
	registry    *driver.Registry
	prober      *probe.Prober
	logger      *slog.Logger
	httpSrv     *http.Server
}

// NewServer creates the Ingress HTTP server.
func NewServer(
	addr string,
	mqttHost string,
	topicPrefix string,
	mqtt MQTTStatus,
	store *config.DeviceStore,
	eng *engine.Engine,
	registry *driver.Registry,
	logger *slog.Logger,
) *Server {
	if topicPrefix == "" {
		topicPrefix = "hasapp"
	}
	s := &Server{
		addr:        addr,
		mqttHost:    mqttHost,
		topicPrefix: topicPrefix,
		mqtt:        mqtt,
		store:       store,
		eng:         eng,
		registry:    registry,
		prober:      probe.New(registry, logger),
		logger:      logger,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", s.handleStatus)
	mux.HandleFunc("GET /api/ports", s.handlePorts)
	mux.HandleFunc("POST /api/ports/probe", s.handleProbePorts)
	mux.HandleFunc("GET /api/devices", s.handleListDevices)
	mux.HandleFunc("POST /api/devices", s.handleUpsertDevice)
	mux.HandleFunc("GET /api/devices/{id}", s.handleGetDevice)
	mux.HandleFunc("DELETE /api/devices/{id}", s.handleDeleteDevice)
	mux.HandleFunc("POST /api/devices/{id}/poll", s.handleForcePoll)
	mux.HandleFunc("POST /api/devices/{id}/raw", s.handleRawCommand)
	mux.HandleFunc("POST /api/devices/{id}/write", s.handleWrite)
	mux.HandleFunc("POST /api/devices/{id}/config", s.handleApplyConfig)
	mux.HandleFunc("GET /api/devices/{id}/entities/{entity_id}", s.handleGetEntity)
	mux.HandleFunc("PUT /api/devices/{id}/entities/{entity_id}", s.handleSetEntity)
	mux.HandleFunc("POST /api/devices/{id}/entities/{entity_id}", s.handleSetEntity)
	mux.HandleFunc("GET /api/events", s.handleEvents)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	sub, _ := fs.Sub(uiFS, "ui")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	s.httpSrv = &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Start begins listening for HTTP requests until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	s.logger.Info("Ingress web UI listening", "addr", s.addr)
	errCh := make(chan error, 1)
	go func() {
		if err := s.httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.httpSrv.Shutdown(shutCtx)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, _ *http.Request) {
	resp := map[string]any{
		"mqtt_connected": s.mqtt != nil && s.mqtt.Connected(),
		"mqtt_host":      s.mqttHost,
		"topic_prefix":   s.topicPrefix,
		"drivers":        s.registry.List(),
		"ports":          serial.DiscoverPorts(),
		"devices":        s.eng.ListSnapshots(),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleListDevices(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.eng.ListSnapshots())
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snap, ok := s.eng.GetSnapshot(id)
	if !ok {
		http.Error(w, fmt.Sprintf("device %q not found", id), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleForcePoll(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if err := s.eng.ForcePoll(ctx, id); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	snap, _ := s.eng.GetSnapshot(id)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleRawCommand(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Command string `json:"command"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid json: %v", err), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := s.eng.RawCommand(ctx, id, req.Command)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"response": out})
}

func (s *Server) handleGetEntity(w http.ResponseWriter, r *http.Request) {
	devID := r.PathValue("id")
	entID := r.PathValue("entity_id")
	snap, ok := s.eng.GetSnapshot(devID)
	if !ok {
		http.Error(w, fmt.Sprintf("device %q not found", devID), http.StatusNotFound)
		return
	}
	for _, ent := range snap.Entities {
		if ent.ID == entID {
			resp := map[string]any{
				"device_id":   devID,
				"entity":      ent,
				"value":       snap.Values[entID],
				"online":      snap.Online,
				"last_poll":   snap.LastPoll,
				"state_topic": fmt.Sprintf("%s/%s/state", s.topicPrefix, devID),
			}
			if ent.Writable {
				resp["command_topic"] = fmt.Sprintf("%s/%s/set/%s", s.topicPrefix, devID, entID)
			}
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}
	http.Error(w, fmt.Sprintf("entity %q not found on device %q", entID, devID), http.StatusNotFound)
}

func (s *Server) handleSetEntity(w http.ResponseWriter, r *http.Request) {
	devID := r.PathValue("id")
	entID := r.PathValue("entity_id")
	var req struct {
		Value any `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid json: %v", err), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.eng.Write(ctx, devID, entID, req.Value); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	snap, _ := s.eng.GetSnapshot(devID)
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"device_id": devID,
		"entity_id": entID,
		"value":     snap.Values[entID],
	})
}

func (s *Server) handlePorts(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, serial.DiscoverPorts())
}

func (s *Server) handleProbePorts(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Port string `json:"port"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()

	var matches []probe.Match
	if req.Port != "" {
		target := serial.PortInfo{Path: req.Port, Kind: "serial"}
		for _, p := range serial.DiscoverPorts() {
			if p.Path == req.Port || p.RealPath == req.Port {
				target = p
				break
			}
		}
		if m, ok := s.prober.ProbePort(ctx, target); ok {
			matches = append(matches, m)
		}
	} else {
		busy := make(map[string]bool)
		for _, snap := range s.eng.ListSnapshots() {
			if snap.Config.Enabled && snap.Config.Connection.Address != "" {
				busy[serial.CanonicalPath(snap.Config.Connection.Address)] = true
			}
		}
		matches = s.prober.ProbeAll(ctx, busy)
	}
	if matches == nil {
		matches = []probe.Match{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"matches": matches})
}

func (s *Server) handleUpsertDevice(w http.ResponseWriter, r *http.Request) {
	var cfg model.DeviceConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		http.Error(w, fmt.Sprintf("invalid json: %v", err), http.StatusBadRequest)
		return
	}
	if _, ok := s.registry.Get(cfg.Driver); !ok {
		http.Error(w, fmt.Sprintf("unknown driver %q", cfg.Driver), http.StatusBadRequest)
		return
	}
	if err := s.store.Upsert(cfg); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.eng.UpsertDevice(cfg); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "id": cfg.ID})
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		http.Error(w, "missing device id", http.StatusBadRequest)
		return
	}
	if err := s.store.Delete(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.eng.RemoveDevice(id)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted", "id": id})
}

func (s *Server) handleWrite(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		EntityID string `json:"entity_id"`
		Value    any    `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid json: %v", err), http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if err := s.eng.Write(ctx, id, req.EntityID, req.Value); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleApplyConfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		Changes map[string]any `json:"changes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, fmt.Sprintf("invalid json: %v", err), http.StatusBadRequest)
		return
	}
	if len(req.Changes) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"applied": []string{}, "errors": map[string]string{}})
		return
	}

	applied := make([]string, 0, len(req.Changes))
	errs := make(map[string]string)

	for entityID, val := range req.Changes {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		err := s.eng.Write(ctx, id, entityID, val)
		cancel()
		if err != nil {
			errs[entityID] = err.Error()
		} else {
			applied = append(applied, entityID)
		}
	}

	status := http.StatusOK
	if len(errs) > 0 && len(applied) == 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{
		"applied": applied,
		"errors":  errs,
	})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, unsub := s.eng.Subscribe(64)
	defer unsub()

	keepalive := time.NewTicker(20 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		case ev := <-ch:
			payload, err := json.Marshal(map[string]any{
				"type":      ev.Type,
				"device_id": ev.DeviceID,
				"snapshot":  ev.Snapshot,
			})
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
			flusher.Flush()
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

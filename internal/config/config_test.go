package config

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/sigxcpu/hasapp/internal/model"
)

func TestDeviceStoreCRUD(t *testing.T) {
	dir := t.TempDir()
	store, err := NewDeviceStore(dir)
	if err != nil {
		t.Fatalf("NewDeviceStore: %v", err)
	}
	if got := store.List(); len(got) != 0 {
		t.Fatalf("expected 0 devices, got %d", len(got))
	}

	dev := model.DeviceConfig{
		ID:      "deye_main",
		Name:    "Main Deye Inverter",
		Driver:  "deye_1p",
		Enabled: true,
		Connection: model.ConnectionConfig{
			Type:     model.ConnSerial,
			Address:  "/dev/ttyUSB0",
			BaudRate: 9600,
			SlaveID:  1,
		},
		PollIntervalSec: 5,
	}
	if err := store.Upsert(dev); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// Reload from disk to verify persistence.
	store2, err := NewDeviceStore(dir)
	if err != nil {
		t.Fatalf("reload store: %v", err)
	}
	got, ok := store2.Get("deye_main")
	if !ok {
		t.Fatal("device not found after reload")
	}
	if got.Name != dev.Name || got.Connection.Address != dev.Connection.Address {
		t.Fatalf("unexpected device after reload: %+v", got)
	}

	if err := store2.Delete("deye_main"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if len(store2.List()) != 0 {
		t.Fatal("expected empty store after delete")
	}
}

func TestLoadSupervisorMQTT(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/services/mqtt" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":"ok","data":{"host":"core-mosquitto","port":1883,"ssl":false,"username":"addons","password":"secret"}}`))
	}))
	defer srv.Close()

	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "options.json"), []byte(`{"log_level":"debug","topic_prefix":"solar"}`), 0o600)

	t.Setenv("HASAPP_DATA_DIR", dir)
	t.Setenv("SUPERVISOR_TOKEN", "test-token")
	t.Setenv("SUPERVISOR_URL", srv.URL)

	cfg, err := Load(context.Background(), nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LogLevel != "debug" {
		t.Fatalf("expected log_level=debug, got %q", cfg.LogLevel)
	}
	if cfg.MQTT.Host != "core-mosquitto" || cfg.MQTT.Username != "addons" || cfg.MQTT.Password != "secret" {
		t.Fatalf("unexpected MQTT config: %+v", cfg.MQTT)
	}
	if cfg.MQTT.TopicPrefix != "solar" {
		t.Fatalf("expected topic_prefix=solar, got %q", cfg.MQTT.TopicPrefix)
	}
}

package config

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/sigxcpu/hasapp/internal/model"
)

// MQTTConfig holds broker connection and Home Assistant discovery settings.
type MQTTConfig struct {
	Host            string `json:"mqtt_host"`
	Port            int    `json:"mqtt_port"`
	Username        string `json:"mqtt_username"`
	Password        string `json:"mqtt_password"`
	TLS             bool   `json:"mqtt_tls"`
	TopicPrefix     string `json:"topic_prefix"`
	DiscoveryPrefix string `json:"discovery_prefix"`
	ClientID        string `json:"client_id"`
}

// BrokerURL returns the formatted paho broker URI.
func (m MQTTConfig) BrokerURL() string {
	scheme := "tcp"
	if m.TLS {
		scheme = "ssl"
	}
	port := m.Port
	if port <= 0 {
		if m.TLS {
			port = 8883
		} else {
			port = 1883
		}
	}
	return fmt.Sprintf("%s://%s:%d", scheme, m.Host, port)
}

// AppConfig holds top-level runtime settings for hasapp.
type AppConfig struct {
	DataDir    string     `json:"-"`
	ListenAddr string     `json:"-"`
	LogLevel   string     `json:"log_level"`
	MQTT       MQTTConfig `json:"-"`
}

type addonOptions struct {
	LogLevel        string `json:"log_level"`
	MQTTHost        string `json:"mqtt_host"`
	MQTTPort        int    `json:"mqtt_port"`
	MQTTUsername    string `json:"mqtt_username"`
	MQTTPassword    string `json:"mqtt_password"`
	MQTTTLS         bool   `json:"mqtt_tls"`
	TopicPrefix     string `json:"topic_prefix"`
	DiscoveryPrefix string `json:"discovery_prefix"`
}

// Load resolves AppConfig from defaults, HA /data/options.json, HA Supervisor MQTT API, and env vars.
func Load(ctx context.Context, logger *slog.Logger) (AppConfig, error) {
	cfg := AppConfig{
		DataDir:    envOr("HASAPP_DATA_DIR", "/data"),
		ListenAddr: envOr("HASAPP_LISTEN_ADDR", ":8099"),
		LogLevel:   "info",
		MQTT: MQTTConfig{
			Port:            1883,
			TopicPrefix:     "hasapp",
			DiscoveryPrefix: "homeassistant",
			ClientID:        "hasapp",
		},
	}

	// 1. Load Home Assistant App options.json if present.
	optPath := filepath.Join(cfg.DataDir, "options.json")
	if raw, err := os.ReadFile(optPath); err == nil {
		var opts addonOptions
		if err := json.Unmarshal(raw, &opts); err != nil {
			return cfg, fmt.Errorf("parse %s: %w", optPath, err)
		}
		if opts.LogLevel != "" {
			cfg.LogLevel = opts.LogLevel
		}
		if opts.MQTTHost != "" {
			cfg.MQTT.Host = opts.MQTTHost
		}
		if opts.MQTTPort > 0 {
			cfg.MQTT.Port = opts.MQTTPort
		}
		if opts.MQTTUsername != "" {
			cfg.MQTT.Username = opts.MQTTUsername
		}
		if opts.MQTTPassword != "" {
			cfg.MQTT.Password = opts.MQTTPassword
		}
		cfg.MQTT.TLS = opts.MQTTTLS
		if opts.TopicPrefix != "" {
			cfg.MQTT.TopicPrefix = strings.Trim(opts.TopicPrefix, "/")
		}
		if opts.DiscoveryPrefix != "" {
			cfg.MQTT.DiscoveryPrefix = strings.Trim(opts.DiscoveryPrefix, "/")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return cfg, fmt.Errorf("read %s: %w", optPath, err)
	}

	// 2. Environment overrides (useful for standalone Docker or local runs).
	if v := os.Getenv("HASAPP_LOG_LEVEL"); v != "" {
		cfg.LogLevel = v
	}
	if v := os.Getenv("HASAPP_MQTT_HOST"); v != "" {
		cfg.MQTT.Host = v
	}
	if v := os.Getenv("HASAPP_MQTT_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 {
			cfg.MQTT.Port = p
		}
	}
	if v := os.Getenv("HASAPP_MQTT_USERNAME"); v != "" {
		cfg.MQTT.Username = v
	}
	if v := os.Getenv("HASAPP_MQTT_PASSWORD"); v != "" {
		cfg.MQTT.Password = v
	}
	if v := os.Getenv("HASAPP_MQTT_TLS"); v == "true" || v == "1" {
		cfg.MQTT.TLS = true
	}
	if v := os.Getenv("HASAPP_TOPIC_PREFIX"); v != "" {
		cfg.MQTT.TopicPrefix = strings.Trim(v, "/")
	}
	if v := os.Getenv("HASAPP_DISCOVERY_PREFIX"); v != "" {
		cfg.MQTT.DiscoveryPrefix = strings.Trim(v, "/")
	}
	if v := os.Getenv("HASAPP_MQTT_CLIENT_ID"); v != "" {
		cfg.MQTT.ClientID = v
	}

	// 3. Auto-discover MQTT credentials from Home Assistant Supervisor when host is unset.
	if cfg.MQTT.Host == "" {
		if token := os.Getenv("SUPERVISOR_TOKEN"); token != "" {
			supURL := envOr("SUPERVISOR_URL", "http://supervisor")
			if discovered, err := fetchSupervisorMQTT(ctx, supURL, token); err == nil {
				cfg.MQTT.Host = discovered.Host
				if discovered.Port > 0 {
					cfg.MQTT.Port = discovered.Port
				}
				cfg.MQTT.Username = discovered.Username
				cfg.MQTT.Password = discovered.Password
				cfg.MQTT.TLS = discovered.SSL
				if logger != nil {
					logger.Info("discovered MQTT service via Home Assistant Supervisor",
						"host", cfg.MQTT.Host, "port", cfg.MQTT.Port, "tls", cfg.MQTT.TLS)
				}
			} else if logger != nil {
				logger.Warn("failed to query Supervisor MQTT service", "error", err)
			}
		}
	}

	return cfg, nil
}

type supervisorMQTTResp struct {
	Result string `json:"result"`
	Data   struct {
		Host     string `json:"host"`
		Port     int    `json:"port"`
		SSL      bool   `json:"ssl"`
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"data"`
}

func fetchSupervisorMQTT(ctx context.Context, baseURL, token string) (struct {
	Host     string
	Port     int
	SSL      bool
	Username string
	Password string
}, error) {
	var out struct {
		Host     string
		Port     int
		SSL      bool
		Username string
		Password string
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/services/mqtt", nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return out, fmt.Errorf("supervisor returned status %d", resp.StatusCode)
	}
	var body supervisorMQTTResp
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return out, err
	}
	if body.Data.Host == "" {
		return out, errors.New("supervisor returned empty MQTT host")
	}
	out.Host = body.Data.Host
	out.Port = body.Data.Port
	out.SSL = body.Data.SSL
	out.Username = body.Data.Username
	out.Password = body.Data.Password
	return out, nil
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// DeviceFile is the on-disk YAML schema for configured devices.
type DeviceFile struct {
	Devices []model.DeviceConfig `yaml:"devices"`
}

// DeviceStore manages thread-safe persistence of devices.yaml.
type DeviceStore struct {
	mu      sync.RWMutex
	path    string
	devices []model.DeviceConfig
}

// NewDeviceStore loads or initializes <dataDir>/devices.yaml.
func NewDeviceStore(dataDir string) (*DeviceStore, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data dir %s: %w", dataDir, err)
	}
	s := &DeviceStore{
		path: filepath.Join(dataDir, "devices.yaml"),
	}
	if err := s.reload(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *DeviceStore) reload() error {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.devices = nil
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", s.path, err)
	}
	var df DeviceFile
	if err := yaml.Unmarshal(raw, &df); err != nil {
		return fmt.Errorf("parse %s: %w", s.path, err)
	}
	s.devices = df.Devices
	return nil
}

// List returns a copy of all configured devices.
func (s *DeviceStore) List() []model.DeviceConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.DeviceConfig, len(s.devices))
	copy(out, s.devices)
	return out
}

// Get returns a device by ID.
func (s *DeviceStore) Get(id string) (model.DeviceConfig, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, d := range s.devices {
		if d.ID == id {
			return d, true
		}
	}
	return model.DeviceConfig{}, false
}

// Upsert validates and creates or updates a device, persisting atomically.
func (s *DeviceStore) Upsert(cfg model.DeviceConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	replaced := false
	for i := range s.devices {
		if s.devices[i].ID == cfg.ID {
			s.devices[i] = cfg
			replaced = true
			break
		}
	}
	if !replaced {
		s.devices = append(s.devices, cfg)
	}
	return s.saveLocked()
}

// Delete removes a device by ID, persisting atomically.
func (s *DeviceStore) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.devices[:0]
	for _, d := range s.devices {
		if d.ID != id {
			next = append(next, d)
		}
	}
	s.devices = next
	return s.saveLocked()
}

func (s *DeviceStore) saveLocked() error {
	data, err := yaml.Marshal(DeviceFile{Devices: s.devices})
	if err != nil {
		return fmt.Errorf("marshal devices: %w", err)
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename devices file: %w", err)
	}
	return nil
}

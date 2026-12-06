package mqtt

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"

	"github.com/sigxcpu/hasapp/internal/config"
	"github.com/sigxcpu/hasapp/internal/engine"
	"github.com/sigxcpu/hasapp/internal/model"
)

// Bridge publishes device telemetry via Home Assistant MQTT Discovery and routes set commands.
type Bridge struct {
	cfg    config.MQTTConfig
	eng    *engine.Engine
	logger *slog.Logger

	client paho.Client

	mu           sync.Mutex
	publishedSig map[string]string // deviceID -> fingerprint of (DeviceInfo + entity count)
	stopCh       chan struct{}
	unsub     func()
}

// NewBridge creates a Home Assistant MQTT Discovery bridge.
func NewBridge(cfg config.MQTTConfig, eng *engine.Engine, logger *slog.Logger) *Bridge {
	return &Bridge{
		cfg:          cfg,
		eng:          eng,
		logger:       logger,
		publishedSig: make(map[string]string),
		stopCh:       make(chan struct{}),
	}
}

// Start connects to the MQTT broker (if configured) and begins forwarding engine events.
func (b *Bridge) Start(ctx context.Context) error {
	if b.cfg.Host == "" {
		b.logger.Warn("MQTT host not configured; running without MQTT publishing")
		return nil
	}

	opts := paho.NewClientOptions().
		AddBroker(b.cfg.BrokerURL()).
		SetClientID(b.cfg.ClientID).
		SetAutoReconnect(true).
		SetConnectRetry(true).
		SetConnectRetryInterval(5 * time.Second).
		SetKeepAlive(30 * time.Second).
		SetWill(b.bridgeStatusTopic(), "offline", 1, true)

	if b.cfg.Username != "" {
		opts.SetUsername(b.cfg.Username)
		opts.SetPassword(b.cfg.Password)
	}

	opts.SetOnConnectHandler(func(c paho.Client) {
		b.logger.Info("MQTT connected", "broker", b.cfg.BrokerURL())
		c.Publish(b.bridgeStatusTopic(), 1, true, "online")

		// Subscribe to control commands: <prefix>/<device_id>/set/<entity_id>
		cmdTopic := fmt.Sprintf("%s/+/set/+", b.cfg.TopicPrefix)
		if tok := c.Subscribe(cmdTopic, 1, b.handleCommand); tok.Wait() && tok.Error() != nil {
			b.logger.Error("MQTT subscribe command topic failed", "topic", cmdTopic, "error", tok.Error())
		}

		// Subscribe to raw command passthrough: <prefix>/<device_id>/raw/command
		rawTopic := fmt.Sprintf("%s/+/raw/command", b.cfg.TopicPrefix)
		if tok := c.Subscribe(rawTopic, 1, b.handleRawCommand); tok.Wait() && tok.Error() != nil {
			b.logger.Error("MQTT subscribe raw topic failed", "topic", rawTopic, "error", tok.Error())
		}

		// Re-publish discovery configs whenever Home Assistant restarts.
		haStatus := fmt.Sprintf("%s/status", b.cfg.DiscoveryPrefix)
		if tok := c.Subscribe(haStatus, 1, b.handleHAStatus); tok.Wait() && tok.Error() != nil {
			b.logger.Error("MQTT subscribe HA status failed", "topic", haStatus, "error", tok.Error())
		}

		b.publishAllDiscovery()
	})

	opts.SetConnectionLostHandler(func(_ paho.Client, err error) {
		b.logger.Warn("MQTT connection lost", "error", err)
	})

	b.client = paho.NewClient(opts)
	tok := b.client.Connect()
	if !tok.WaitTimeout(10 * time.Second) {
		b.logger.Warn("MQTT initial connect timed out; will keep retrying in background", "broker", b.cfg.BrokerURL())
	} else if tok.Error() != nil {
		b.logger.Warn("MQTT initial connect failed; will keep retrying in background", "error", tok.Error())
	}

	evCh, unsub := b.eng.Subscribe(256)
	b.unsub = unsub
	go b.loop(ctx, evCh)
	return nil
}

// Stop publishes offline availability and disconnects cleanly.
func (b *Bridge) Stop() {
	if b.unsub != nil {
		b.unsub()
	}
	select {
	case <-b.stopCh:
	default:
		close(b.stopCh)
	}
	if b.client != nil && b.client.IsConnected() {
		tok := b.client.Publish(b.bridgeStatusTopic(), 1, true, "offline")
		tok.WaitTimeout(2 * time.Second)
		b.client.Disconnect(500)
	}
}

// Connected reports whether the MQTT broker session is currently active.
func (b *Bridge) Connected() bool {
	return b.client != nil && b.client.IsConnected()
}

func (b *Bridge) loop(ctx context.Context, evCh <-chan engine.Event) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-b.stopCh:
			return
		case ev := <-evCh:
			if !b.Connected() {
				continue
			}
			switch ev.Type {
			case engine.EventSnapshot:
				b.handleSnapshot(ev.Snapshot)
			case engine.EventRemoved:
				b.clearDevice(ev.Snapshot)
			}
		}
	}
}

func (b *Bridge) handleSnapshot(snap model.DeviceSnapshot) {
	var subSig strings.Builder
	for _, sd := range snap.SubDevices {
		fmt.Fprintf(&subSig, ";%s:%s:%s:%d", sd.ID, sd.Info.Model, sd.Info.SerialNumber, len(sd.Entities))
	}
	sig := fmt.Sprintf("%s|%s|%s|%s|%s|%d%s",
		snap.Config.Name, snap.Info.Manufacturer, snap.Info.Model,
		snap.Info.SerialNumber, snap.Info.FirmwareVersion, len(snap.Entities), subSig.String())

	b.mu.Lock()
	prevSig := b.publishedSig[snap.Config.ID]
	needPub := len(snap.Entities) > 0 && prevSig != sig
	if needPub {
		b.publishedSig[snap.Config.ID] = sig
	}
	b.mu.Unlock()

	if needPub {
		b.publishDiscovery(snap)
	}

	avail := "offline"
	if snap.Online {
		avail = "online"
	}
	b.client.Publish(b.deviceAvailabilityTopic(snap.Config.ID), 1, true, avail)

	if snap.Online && len(snap.Values) > 0 {
		payload, err := json.Marshal(snap.Values)
		if err != nil {
			b.logger.Error("marshal state payload", "device", snap.Config.ID, "error", err)
			return
		}
		b.client.Publish(b.deviceStateTopic(snap.Config.ID), 0, false, payload)
	}
}

func (b *Bridge) publishAllDiscovery() {
	b.mu.Lock()
	clear(b.publishedSig)
	b.mu.Unlock()

	for _, snap := range b.eng.ListSnapshots() {
		b.handleSnapshot(snap)
	}
}

func (b *Bridge) publishDiscovery(snap model.DeviceSnapshot) {
	devID := snap.Config.ID
	deviceObj := map[string]any{
		"identifiers":  []string{"hasapp_" + devID},
		"name":         snap.Config.Name,
		"manufacturer": snap.Info.Manufacturer,
		"model":        snap.Info.Model,
	}
	if snap.Info.SerialNumber != "" {
		deviceObj["serial_number"] = snap.Info.SerialNumber
	}
	if snap.Info.FirmwareVersion != "" {
		deviceObj["sw_version"] = snap.Info.FirmwareVersion
	}

	availability := []map[string]string{
		{"topic": b.bridgeStatusTopic()},
		{"topic": b.deviceAvailabilityTopic(devID)},
	}

	stateTopic := b.deviceStateTopic(devID)

	publishEntities := func(nodeKey string, deviceObj map[string]any, entities []model.Entity) {
		for _, ent := range entities {
			uniqueID := fmt.Sprintf("hasapp_%s_%s", devID, ent.ID)
			cfg := map[string]any{
				"unique_id":         uniqueID,
				"object_id":         fmt.Sprintf("%s_%s", devID, ent.ID),
				"name":              ent.Name,
				"device":            deviceObj,
				"availability":      availability,
				"availability_mode": "all",
			}

			switch ent.Component {
			case model.ComponentSwitch:
				cfg["state_topic"] = stateTopic
				cfg["value_template"] = fmt.Sprintf("{{ 'ON' if value_json.%s else 'OFF' }}", ent.ID)
				cfg["payload_on"] = "ON"
				cfg["payload_off"] = "OFF"
				cfg["state_on"] = "ON"
				cfg["state_off"] = "OFF"
			case model.ComponentBinarySensor:
				cfg["state_topic"] = stateTopic
				cfg["value_template"] = fmt.Sprintf("{{ 'ON' if value_json.%s else 'OFF' }}", ent.ID)
				cfg["payload_on"] = "ON"
				cfg["payload_off"] = "OFF"
			case model.ComponentButton:
				cfg["payload_press"] = "PRESS"
			default:
				cfg["state_topic"] = stateTopic
				cfg["value_template"] = fmt.Sprintf("{{ value_json.%s }}", ent.ID)
			}

			if ent.DeviceClass != "" {
				cfg["device_class"] = ent.DeviceClass
			}
			if ent.StateClass != "" {
				cfg["state_class"] = ent.StateClass
			}
			if ent.Unit != "" {
				cfg["unit_of_measurement"] = ent.Unit
			}
			if ent.EntityCategory != "" {
				cfg["entity_category"] = ent.EntityCategory
			}
			if ent.Icon != "" {
				cfg["icon"] = ent.Icon
			}
			if ent.Precision != nil {
				cfg["suggested_display_precision"] = *ent.Precision
			}

			if ent.Writable {
				cfg["command_topic"] = b.deviceCommandTopic(devID, ent.ID)
				switch ent.Component {
				case model.ComponentNumber:
					cfg["min"] = ent.Min
					cfg["max"] = ent.Max
					if ent.Step > 0 {
						cfg["step"] = ent.Step
					}
					cfg["mode"] = "box"
				case model.ComponentSelect:
					cfg["options"] = ent.Options
				case model.ComponentText:
					if ent.Pattern != "" {
						cfg["pattern"] = ent.Pattern
					}
				}
			}

			payload, err := json.Marshal(cfg)
			if err != nil {
				b.logger.Error("marshal discovery config", "entity", uniqueID, "error", err)
				continue
			}
			topic := b.discoveryTopic(ent.Component, nodeKey, ent.ID)
			b.client.Publish(topic, 1, true, payload)
		}
	}

	publishEntities(devID, deviceObj, snap.Entities)

	for _, sd := range snap.SubDevices {
		subNode := fmt.Sprintf("%s_%s", devID, sd.ID)
		subDevObj := map[string]any{
			"identifiers":  []string{"hasapp_" + subNode},
			"via_device":   "hasapp_" + devID,
			"name":         sd.Name,
			"manufacturer": sd.Info.Manufacturer,
			"model":        sd.Info.Model,
		}
		if sd.Info.SerialNumber != "" {
			subDevObj["serial_number"] = sd.Info.SerialNumber
		}
		if sd.Info.FirmwareVersion != "" {
			subDevObj["sw_version"] = sd.Info.FirmwareVersion
		}
		publishEntities(subNode, subDevObj, sd.Entities)
	}
}

func (b *Bridge) clearDevice(snap model.DeviceSnapshot) {
	devID := snap.Config.ID
	b.mu.Lock()
	delete(b.publishedSig, devID)
	b.mu.Unlock()

	if !b.Connected() {
		return
	}
	b.client.Publish(b.deviceAvailabilityTopic(devID), 1, true, "offline")
	for _, ent := range snap.Entities {
		topic := b.discoveryTopic(ent.Component, devID, ent.ID)
		b.client.Publish(topic, 1, true, "")
	}
	for _, sd := range snap.SubDevices {
		subNode := fmt.Sprintf("%s_%s", devID, sd.ID)
		for _, ent := range sd.Entities {
			topic := b.discoveryTopic(ent.Component, subNode, ent.ID)
			b.client.Publish(topic, 1, true, "")
		}
	}
}

func (b *Bridge) handleHAStatus(_ paho.Client, msg paho.Message) {
	if strings.TrimSpace(string(msg.Payload())) == "online" {
		b.logger.Info("Home Assistant came online; re-publishing MQTT discovery configs")
		b.publishAllDiscovery()
	}
}

func (b *Bridge) handleCommand(_ paho.Client, msg paho.Message) {
	// Expected topic: <prefix>/<device_id>/set/<entity_id>
	rel := strings.TrimPrefix(msg.Topic(), b.cfg.TopicPrefix+"/")
	parts := strings.Split(rel, "/")
	if len(parts) != 3 || parts[1] != "set" {
		return
	}
	devID, entityID := parts[0], parts[2]
	payload := strings.TrimSpace(string(msg.Payload()))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := b.eng.Write(ctx, devID, entityID, payload); err != nil {
		b.logger.Warn("MQTT command failed", "device", devID, "entity", entityID, "payload", payload, "error", err)
	}
}

func (b *Bridge) handleRawCommand(_ paho.Client, msg paho.Message) {
	// Expected topic: <prefix>/<device_id>/raw/command
	rel := strings.TrimPrefix(msg.Topic(), b.cfg.TopicPrefix+"/")
	parts := strings.Split(rel, "/")
	if len(parts) != 3 || parts[1] != "raw" || parts[2] != "command" {
		return
	}
	devID := parts[0]
	cmd := strings.TrimSpace(string(msg.Payload()))
	if cmd == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := b.eng.RawCommand(ctx, devID, cmd)
	respTopic := fmt.Sprintf("%s/%s/raw/response", b.cfg.TopicPrefix, devID)
	if err != nil {
		b.client.Publish(respTopic, 0, false, "ERROR: "+err.Error())
		return
	}
	b.client.Publish(respTopic, 0, false, out)
}

func (b *Bridge) bridgeStatusTopic() string {
	return fmt.Sprintf("%s/bridge/status", b.cfg.TopicPrefix)
}

func (b *Bridge) deviceAvailabilityTopic(devID string) string {
	return fmt.Sprintf("%s/%s/availability", b.cfg.TopicPrefix, devID)
}

func (b *Bridge) deviceStateTopic(devID string) string {
	return fmt.Sprintf("%s/%s/state", b.cfg.TopicPrefix, devID)
}

func (b *Bridge) deviceCommandTopic(devID, entityID string) string {
	return fmt.Sprintf("%s/%s/set/%s", b.cfg.TopicPrefix, devID, entityID)
}

func (b *Bridge) discoveryTopic(comp model.Component, devID, entityID string) string {
	return fmt.Sprintf("%s/%s/hasapp_%s/%s/config", b.cfg.DiscoveryPrefix, comp, devID, entityID)
}

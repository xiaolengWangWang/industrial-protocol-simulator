package main

import (
	"encoding/json"
	"testing"
	"time"
)

func TestOPCUAPointMappingsHonorConfiguredAliases(t *testing.T) {
	points := []*Point{
		{ID: "default_point", Value: 1.0},
		{ID: "aliased_point", Value: 2.0, Address: map[string]string{"opcua": "ns=2;s=plant.temperature"}},
		{ID: "duplicate_point", Value: 3.0, Address: map[string]string{"opcua": "ns=2;s=plant.temperature"}},
		{ID: "wrong_namespace", Value: 4.0, Address: map[string]string{"opcua": "ns=3;s=ignored"}},
	}

	data, aliases := opcuaPointMappings(points)
	if len(data) != 3 || data["default_point"] != 1.0 || data["plant.temperature"] != 2.0 || data["wrong_namespace"] != 4.0 {
		t.Fatalf("OPC UA data mapping = %#v", data)
	}
	if aliases["plant.temperature"] != "aliased_point" {
		t.Fatalf("OPC UA alias mapping = %#v", aliases)
	}
	if _, exists := aliases["duplicate_point"]; exists {
		t.Fatalf("duplicate OPC UA alias was not skipped: %#v", aliases)
	}
}

func TestMQTTPointAddressesDrivePayloadAndCommands(t *testing.T) {
	store := newStore(defaultConfig())
	store.mu.Lock()
	store.points[mqttDeviceID]["m_001opening_p"].Address["mqtt"] = "telemetry.bypass_target / command.bypass_target"
	store.points[mqttDeviceID]["m_027p_1"].Address["mqtt"] = "telemetry.zone_pressure / command.zone_pressure"
	store.mu.Unlock()
	service := &mqttDeviceService{store: store}

	payload, err := service.telemetryPayload(time.Unix(1, 0), 7)
	if err != nil {
		t.Fatal(err)
	}
	var message struct {
		Telemetry map[string]any `json:"telemetry"`
	}
	if err := json.Unmarshal(payload, &message); err != nil {
		t.Fatal(err)
	}
	if message.Telemetry["bypass_target"] != 8.0 {
		t.Fatalf("MQTT aliased telemetry = %#v", message.Telemetry["bypass_target"])
	}
	if _, exists := message.Telemetry["m_001opening_p"]; exists {
		t.Fatal("MQTT payload retained point ID instead of configured telemetry alias")
	}

	if err := service.applyCommand(map[string]any{"point": "bypass_target", "value": 42.0}); err != nil {
		t.Fatalf("MQTT single alias command: %v", err)
	}
	if value, _ := store.PointValue(mqttDeviceID, "m_001opening_p"); value != 42.0 {
		t.Fatalf("MQTT single alias value = %#v", value)
	}
	if err := service.applyCommand(map[string]any{"values": map[string]any{"zone_pressure": 130.0}}); err != nil {
		t.Fatalf("MQTT batch alias command: %v", err)
	}
	if value, _ := store.PointValue(mqttDeviceID, "m_027p_1"); value != 130.0 {
		t.Fatalf("MQTT batch alias value = %#v", value)
	}
	if err := service.applyCommand(map[string]any{"point": "m_001opening_p", "value": 43.0}); err != nil {
		t.Fatalf("MQTT point ID compatibility command: %v", err)
	}

	telemetry, command := parseMQTTPointAddress("telemetry.only_alias", "fallback_id")
	if telemetry != "only_alias" || command != "fallback_id" {
		t.Fatalf("MQTT optional command fallback = %q, %q", telemetry, command)
	}
}

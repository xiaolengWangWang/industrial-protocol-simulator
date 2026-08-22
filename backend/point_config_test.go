package main

import (
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPointDefinitionsPersistAndReload(t *testing.T) {
	cfg := defaultConfig()
	cfg.PointsFile = filepath.Join(t.TempDir(), "points.json")
	store := newStore(cfg)
	initial, _ := store.DeviceSnapshot(heatingStationDeviceID)

	custom := &Point{
		ID: "custom_outdoor_temperature", Name: "室外温度（自定义）", Category: "环境",
		Type: "float", Unit: "℃", Value: -3.5, Writable: true, Min: f64(-50), Max: f64(60),
		Address: map[string]string{"modbus": "HR650 ×0.1", "s7": "DB1.DBD800 / REAL"},
	}
	if _, err := store.AddPoint(heatingStationDeviceID, custom, "test"); err != nil {
		t.Fatalf("add point: %v", err)
	}
	if !custom.Custom {
		t.Fatal("new point was not marked custom")
	}

	builtIn := findStationPoint(initial, "m_026t_1")
	builtIn.Name = "一区供温设定（已配置）"
	if _, err := store.UpdatePointDefinition(heatingStationDeviceID, builtIn.ID, builtIn, "test"); err != nil {
		t.Fatalf("update built-in point: %v", err)
	}
	custom.Name = "室外温度"
	custom.Value = -2.25
	custom.Remark = "持久化测试"
	if _, err := store.UpdatePointDefinition(heatingStationDeviceID, custom.ID, custom, "test"); err != nil {
		t.Fatalf("update custom point: %v", err)
	}

	reloaded := newStore(cfg)
	if err := reloaded.LoadPointDefinitions(); err != nil {
		t.Fatalf("reload points: %v", err)
	}
	device, _ := reloaded.DeviceSnapshot(heatingStationDeviceID)
	loadedCustom := findStationPoint(device, custom.ID)
	if loadedCustom == nil || !loadedCustom.Custom || loadedCustom.Name != "室外温度" || loadedCustom.Value != -2.25 || loadedCustom.Remark != "持久化测试" {
		t.Fatalf("unexpected reloaded custom point: %+v", loadedCustom)
	}
	if loaded := findStationPoint(device, builtIn.ID); loaded == nil || loaded.Name != builtIn.Name || loaded.Custom {
		t.Fatalf("unexpected reloaded built-in point: %+v", loaded)
	}
	if err := reloaded.DeletePoint(heatingStationDeviceID, builtIn.ID, "test"); err == nil {
		t.Fatal("built-in point deletion should fail")
	}
	if err := reloaded.DeletePoint(heatingStationDeviceID, custom.ID, "test"); err != nil {
		t.Fatalf("delete custom point: %v", err)
	}

	afterDelete := newStore(cfg)
	if err := afterDelete.LoadPointDefinitions(); err != nil {
		t.Fatalf("reload after delete: %v", err)
	}
	device, _ = afterDelete.DeviceSnapshot(heatingStationDeviceID)
	if findStationPoint(device, custom.ID) != nil || len(device.Points) != len(initial.Points) {
		t.Fatalf("custom point survived delete or count=%d want=%d", len(device.Points), len(initial.Points))
	}
}

func TestHeatingStationCustomAutoPointTicks(t *testing.T) {
	store := newStore(defaultConfig())
	point := &Point{ID: "custom_wave", Name: "自动波动点", Type: "float", Value: 50.0, Auto: true, Min: f64(0), Max: f64(100)}
	if _, err := store.AddPoint(heatingStationDeviceID, point, "test"); err != nil {
		t.Fatalf("add auto point: %v", err)
	}
	cycles := 1000.0
	seconds := (math.Pi/2 - point.wave.Phase + 2*math.Pi*cycles) * point.wave.Period / (2 * math.Pi)
	store.Tick(time.Unix(0, int64(seconds*float64(time.Second))))
	value, _ := store.PointValue(heatingStationDeviceID, point.ID)
	if value == 50.0 {
		t.Fatalf("auto point did not change: %v", value)
	}
}

func TestPointDefinitionRejectsInvalidModbusMappings(t *testing.T) {
	store := newStore(defaultConfig())
	tests := []struct {
		id, pointType, address, errorText string
		value                             any
	}{
		{"duplicate", "float", "HR0 ×0.1", "already used", float64(1)},
		{"wrong_type", "boolean", "HR650", "numeric point", true},
		{"scaled_bit", "integer", "COIL650 ×0.1", "do not support", int64(1)},
		{"wrong_logical", "float", "30001 / HR0", "invalid modbus", float64(1)},
	}
	for _, test := range tests {
		point := &Point{ID: test.id, Name: test.id, Type: test.pointType, Value: test.value, Address: map[string]string{"modbus": test.address}}
		if _, err := store.AddPoint(heatingStationDeviceID, point, "test"); err == nil || !strings.Contains(err.Error(), test.errorText) {
			t.Fatalf("address %q error=%v, want %q", test.address, err, test.errorText)
		}
	}
}

func TestPointDefinitionRejectsDuplicateProtocolMappings(t *testing.T) {
	store := newStore(defaultConfig())
	device, _ := store.DeviceSnapshot(heatingStationDeviceID)
	iecAddress := findStationPoint(device, "m_001t").Address["iec61850"]
	tests := []struct {
		id, kind, address string
	}{
		{"duplicate_s7", "s7", "DB1.DBD0 / REAL"},
		{"duplicate_opcua", "opcua", "ns=2;s=m_001t"},
		{"duplicate_mqtt", "mqtt", "telemetry.m_001t"},
		{"duplicate_http", "http", "telemetry.m_001t"},
		{"duplicate_database", "database", "m_001t"},
		{"duplicate_iec61850", "iec61850", iecAddress},
	}
	for _, test := range tests {
		point := &Point{
			ID: test.id, Name: test.id, Type: "float", Value: 1.0,
			Address: map[string]string{test.kind: test.address},
		}
		if _, err := store.AddPoint(heatingStationDeviceID, point, "test"); err == nil || !strings.Contains(err.Error(), "already used") {
			t.Fatalf("%s address %q error=%v, want duplicate rejection", test.kind, test.address, err)
		}
	}
}

func TestPointDefinitionWebAPI(t *testing.T) {
	server, _ := newWebTestServer(t)
	client := loginWebTestClient(t, server)
	baseURL := server.URL + "/api/v1/devices/" + heatingStationDeviceID + "/points"

	created := requestJSON(t, client, http.MethodPost, baseURL, map[string]any{
		"id": "custom_room_temperature", "name": "室温", "category": "环境", "type": "float",
		"unit": "℃", "value": 21.5, "writable": true, "auto": false, "min": -20, "max": 60,
		"address": map[string]string{"modbus": "HR651 ×0.1", "s7": "DB1.DBD804 / REAL", "http": "telemetry.room_temp / control.room_set"},
	}, http.StatusCreated)
	createdPoint := created["point"].(map[string]any)
	if createdPoint["custom"] != true {
		t.Fatalf("created point custom=%v", createdPoint["custom"])
	}

	pointURL := baseURL + "/custom_room_temperature"
	updated := requestJSON(t, client, http.MethodPut, pointURL, map[string]any{
		"id": "custom_room_temperature", "name": "室内温度", "category": "环境", "database_type": "numeric",
		"type": "float", "unit": "℃", "value": 22.25, "writable": true, "auto": false,
		"address": map[string]string{"modbus": "HR651 ×0.1", "s7": "DB1.DBD804 / REAL", "http": "telemetry.room_temp / control.room_set"},
		"min":     -20, "max": 60, "remark": "可编辑点位", "logic": "手动值", "depends_on": []string{},
	}, http.StatusOK)
	updatedPoint := updated["point"].(map[string]any)
	if updatedPoint["name"] != "室内温度" || updatedPoint["value"] != 22.25 {
		t.Fatalf("unexpected updated point: %v", updatedPoint)
	}
	patched := requestJSON(t, client, http.MethodPatch, pointURL, map[string]any{"remark": "仅修改备注"}, http.StatusOK)
	if patched["value"] != 22.25 || patched["point"].(map[string]any)["remark"] != "仅修改备注" {
		t.Fatalf("metadata patch changed value: %v", patched)
	}
	written := requestJSON(t, client, http.MethodPost, pointURL, map[string]any{"value": 23}, http.StatusOK)
	if written["value"] != float64(23) {
		t.Fatalf("value-only write failed: %v", written)
	}
	telemetry := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/http-device/telemetry", nil, http.StatusOK)
	if telemetry["telemetry"].(map[string]any)["room_temp"] != float64(23) {
		t.Fatalf("HTTP telemetry alias missing: %v", telemetry)
	}
	controlled := requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/http-device/control", map[string]any{"point": "room_set", "value": 24}, http.StatusOK)
	if controlled["applied"].(map[string]any)["room_set"] != float64(24) {
		t.Fatalf("HTTP control alias failed: %v", controlled)
	}
	requestJSON(t, client, http.MethodDelete, baseURL+"/m_026t_1", nil, http.StatusBadRequest)
	requestJSON(t, client, http.MethodDelete, pointURL, nil, http.StatusOK)
	requestJSON(t, client, http.MethodPost, pointURL, map[string]any{"value": 24}, http.StatusNotFound)

	requestJSON(t, client, http.MethodPost, baseURL, map[string]any{
		"id": "custom_bad_address", "name": "错误地址", "type": "float", "value": 1,
		"address": map[string]string{"modbus": "not-an-address"},
	}, http.StatusBadRequest)
}

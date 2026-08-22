package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openSQLiteTestStore(t *testing.T, cfg Config) *Store {
	t.Helper()
	store := newStore(cfg)
	if cfg.DatabaseFile == "" {
		if err := store.LoadPointDefinitions(); err != nil {
			t.Fatalf("load legacy points: %v", err)
		}
	}
	if err := store.OpenDatabase(); err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestSQLiteRestoresCustomDevicePointAndState(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	first := openSQLiteTestStore(t, cfg)
	device := &Device{
		ID: "custom-station", Name: "自定义站", Protocol: "modbus", Description: "持久化设备",
		Endpoint:  "http://127.0.0.1:18082/api/v1/devices/custom-station",
		Endpoints: map[string]string{"http": "http://127.0.0.1:18082/api/v1/devices/custom-station"},
		Enabled:   true, Mode: "auto", Fault: "none",
	}
	if err := first.AddDevice(device, "test"); err != nil {
		t.Fatalf("add device: %v", err)
	}
	point := &Point{ID: "room_temperature", Name: "室温", Type: "float", Unit: "℃", Value: 22.5, Writable: true}
	if _, err := first.AddPoint(device.ID, point, "test"); err != nil {
		t.Fatalf("add point: %v", err)
	}
	disabled := false
	if err := first.SetDevice(device.ID, &disabled, "manual", "stale", "test"); err != nil {
		t.Fatalf("set device: %v", err)
	}
	if _, err := first.SetPoint(device.ID, point.ID, 31.0, "test", true); err != nil {
		t.Fatalf("set runtime value: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}
	second := openSQLiteTestStore(t, cfg)
	snapshot := second.Snapshot(0)
	if len(snapshot.Devices) != 11 {
		t.Fatalf("device count=%d want 11", len(snapshot.Devices))
	}
	restored, ok := second.DeviceSnapshot(device.ID)
	if !ok || restored.Enabled || restored.Mode != "manual" || restored.Fault != "stale" {
		t.Fatalf("unexpected restored device: %+v", restored)
	}
	restoredPoint := findStationPoint(restored, point.ID)
	if restoredPoint == nil || restoredPoint.Value != 31.0 || restoredPoint.Quality != "uncertain" || !restoredPoint.Custom {
		t.Fatalf("unexpected restored point: %+v", restoredPoint)
	}
	for id := range second.defaultDeviceIDs {
		if _, ok := second.DeviceSnapshot(id); !ok {
			t.Fatalf("default device %s was not merged", id)
		}
	}
}

func TestSQLiteRestoresPointEditAndDelete(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	first := openSQLiteTestStore(t, cfg)
	const deviceID = heatingStationDeviceID
	device, _ := first.DeviceSnapshot(deviceID)
	builtIn := findStationPoint(device, "m_026t_1")
	builtIn.Name = "持久化供温设定"
	if _, err := first.UpdatePointDefinition(deviceID, builtIn.ID, builtIn, "test"); err != nil {
		t.Fatalf("update built-in point: %v", err)
	}
	custom := &Point{ID: "custom_pressure", Name: "自定义压力", Type: "float", Unit: "MPa", Value: 0.4}
	if _, err := first.AddPoint(deviceID, custom, "test"); err != nil {
		t.Fatalf("add custom point: %v", err)
	}
	custom.Name = "待删除压力"
	if _, err := first.UpdatePointDefinition(deviceID, custom.ID, custom, "test"); err != nil {
		t.Fatalf("update custom point: %v", err)
	}
	if err := first.DeletePoint(deviceID, custom.ID, "test"); err != nil {
		t.Fatalf("delete custom point: %v", err)
	}
	if _, err := first.SetPoint(deviceID, "m_plc_control_mode", 0, "test", true); err != nil {
		t.Fatalf("persist manual mode point: %v", err)
	}
	if err := first.SetDevice(deviceID, nil, "auto", "", "test"); err != nil {
		t.Fatalf("persist auto device mode: %v", err)
	}
	if _, err := first.SetPoint(deviceID, "m_005f_1", 42, "test", true); err != nil {
		t.Fatalf("persist zone manual override: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}

	second := openSQLiteTestStore(t, cfg)
	restored, _ := second.DeviceSnapshot(deviceID)
	if point := findStationPoint(restored, builtIn.ID); point == nil || point.Name != builtIn.Name || point.Custom {
		t.Fatalf("unexpected restored built-in point: %+v", point)
	}
	if point := findStationPoint(restored, custom.ID); point != nil {
		t.Fatalf("deleted point was restored: %+v", point)
	}
	for pointID, want := range map[string]int64{"m_plc_control_mode": 1, "m_plc_control_mode_1": 0, "m_plc_control_mode_2": 1} {
		if point := findStationPoint(restored, pointID); point == nil || point.Value != want {
			t.Fatalf("mode alias %s was not synchronized: %+v", pointID, point)
		}
	}
}

func TestSQLiteImportsLegacyJSONAndTakesPrecedence(t *testing.T) {
	directory := t.TempDir()
	cfg := defaultConfig()
	cfg.PointsFile = filepath.Join(directory, "points.json")
	cfg.DatabaseFile = filepath.Join(directory, "simulator.db")
	legacy := newStore(cfg)
	point := &Point{ID: "legacy_temperature", Name: "旧 JSON 点位", Type: "float", Value: 18.5, Writable: true}
	if _, err := legacy.AddPoint(heatingStationDeviceID, point, "test"); err != nil {
		t.Fatalf("write legacy JSON: %v", err)
	}

	first := openSQLiteTestStore(t, cfg)
	loaded, _ := first.DeviceSnapshot(heatingStationDeviceID)
	persisted := findStationPoint(loaded, point.ID)
	if persisted == nil {
		t.Fatal("legacy JSON point was not imported")
	}
	persisted.Name = "SQLite 点位"
	if _, err := first.UpdatePointDefinition(heatingStationDeviceID, point.ID, persisted, "test"); err != nil {
		t.Fatalf("update imported point: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}
	if err := os.WriteFile(cfg.PointsFile, []byte("{broken legacy JSON"), 0o644); err != nil {
		t.Fatalf("corrupt stale legacy JSON: %v", err)
	}

	second := openSQLiteTestStore(t, cfg)
	loaded, _ = second.DeviceSnapshot(heatingStationDeviceID)
	if restored := findStationPoint(loaded, point.ID); restored == nil || restored.Name != "SQLite 点位" {
		t.Fatalf("SQLite did not override stale JSON: %+v", restored)
	}
	if err := second.DeletePoint(heatingStationDeviceID, point.ID, "test"); err != nil {
		t.Fatalf("delete imported point: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close second store: %v", err)
	}

	third := openSQLiteTestStore(t, cfg)
	loaded, _ = third.DeviceSnapshot(heatingStationDeviceID)
	if restored := findStationPoint(loaded, point.ID); restored != nil {
		t.Fatalf("SQLite tombstone did not override stale JSON: %+v", restored)
	}
}

func TestSQLiteLegacyImportMergesWithCurrentDefaults(t *testing.T) {
	directory := t.TempDir()
	cfg := defaultConfig()
	cfg.PointsFile = filepath.Join(directory, "points.json")
	cfg.DatabaseFile = filepath.Join(directory, "simulator.db")

	baseline := newStore(cfg)
	device, _ := baseline.DeviceSnapshot(heatingStationDeviceID)
	override := findStationPoint(device, "m_026t_1")
	override.Name = "旧版自定义名称"
	removed := &Point{ID: "retired_builtin", Name: "已退役内置点", Type: "float", Value: 1.0, Address: map[string]string{}}
	custom := &Point{ID: "legacy_custom", Name: "旧版自定义点", Type: "float", Value: 2.0, Custom: true, Address: map[string]string{}}
	data, err := json.Marshal([]*Point{override, removed, custom})
	if err != nil {
		t.Fatalf("encode legacy points: %v", err)
	}
	if err := os.WriteFile(cfg.PointsFile, data, 0o644); err != nil {
		t.Fatalf("write legacy points: %v", err)
	}

	store := openSQLiteTestStore(t, cfg)
	loaded, _ := store.DeviceSnapshot(heatingStationDeviceID)
	if current := findStationPoint(loaded, "m_001t"); current == nil {
		t.Fatal("current built-in point missing after legacy migration")
	}
	if current := findStationPoint(loaded, override.ID); current == nil || current.Name != override.Name {
		t.Fatalf("legacy override not applied: %+v", current)
	}
	if current := findStationPoint(loaded, removed.ID); current != nil {
		t.Fatalf("retired built-in point restored: %+v", current)
	}
	if current := findStationPoint(loaded, custom.ID); current == nil || !current.Custom {
		t.Fatalf("legacy custom point missing: %+v", current)
	}
}

func TestSQLiteOnlyAttemptsLegacyImportOnFirstOpen(t *testing.T) {
	directory := t.TempDir()
	cfg := defaultConfig()
	cfg.PointsFile = filepath.Join(directory, "points.json")
	cfg.DatabaseFile = filepath.Join(directory, "simulator.db")

	first := openSQLiteTestStore(t, cfg)
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}
	if err := os.WriteFile(cfg.PointsFile, []byte("{stale invalid JSON"), 0o644); err != nil {
		t.Fatalf("write stale legacy JSON: %v", err)
	}
	second := openSQLiteTestStore(t, cfg)
	if devices := second.Snapshot(0).Devices; len(devices) != 10 {
		t.Fatalf("device count=%d want 10", len(devices))
	}
}

func TestSQLiteIgnoresRemovedBuiltInOverride(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	first := openSQLiteTestStore(t, cfg)
	stale := &Point{ID: "removed_default_point", Name: "旧版内置点", Type: "float", Value: 1.0, Address: map[string]string{}}
	definition, err := json.Marshal(stale)
	if err != nil {
		t.Fatalf("encode stale point: %v", err)
	}
	if _, err := first.db.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, deleted, updated_at)
VALUES (?, ?, ?, 0, ?)`, heatingStationDeviceID, stale.ID, string(definition), databaseNow()); err != nil {
		t.Fatalf("insert stale point: %v", err)
	}
	if _, err := first.db.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, value_json, deleted, updated_at)
VALUES (?, 'removed_default_value', NULL, '1', 0, ?)`, heatingStationDeviceID, databaseNow()); err != nil {
		t.Fatalf("insert stale value: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}
	second := openSQLiteTestStore(t, cfg)
	device, _ := second.DeviceSnapshot(heatingStationDeviceID)
	if point := findStationPoint(device, stale.ID); point != nil {
		t.Fatalf("removed built-in override was restored: %+v", point)
	}
	if point := findStationPoint(device, "removed_default_value"); point != nil {
		t.Fatalf("removed built-in value was restored: %+v", point)
	}
}

func TestSQLiteRejectsCustomPointCollisionWithNewBuiltIn(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	first := openSQLiteTestStore(t, cfg)
	collision := &Point{ID: "m_001t", Name: "历史自定义点", Type: "float", Value: 1.0, Custom: true, Address: map[string]string{}}
	definition, err := json.Marshal(collision)
	if err != nil {
		t.Fatalf("encode collision: %v", err)
	}
	if _, err := first.db.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, deleted, updated_at)
VALUES (?, ?, ?, 0, ?)`, heatingStationDeviceID, collision.ID, string(definition), databaseNow()); err != nil {
		t.Fatalf("insert collision: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}

	second := newStore(cfg)
	if err := second.OpenDatabase(); err == nil {
		_ = second.Close()
		t.Fatal("custom point collision should stop startup")
	}
}

func TestSQLiteRetainsRetiredDefaultDeviceData(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	first := openSQLiteTestStore(t, cfg)
	const retiredID = "retired-default-device"
	if _, err := first.db.Exec(`
INSERT INTO devices (id, name, protocol, description, endpoint, endpoints_json, enabled, mode, fault, built_in, updated_at)
VALUES (?, '旧默认设备', 'virtual', '', '', '{}', 1, 'auto', 'none', 1, ?)`, retiredID, databaseNow()); err != nil {
		t.Fatalf("insert retired device: %v", err)
	}
	point := &Point{ID: "retired_point", Name: "旧点位", Type: "float", Value: 1.0, Custom: true}
	definition, _ := json.Marshal(point)
	if _, err := first.db.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, deleted, updated_at)
VALUES (?, ?, ?, 0, ?)`, retiredID, point.ID, string(definition), databaseNow()); err != nil {
		t.Fatalf("insert retired point: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}
	second := openSQLiteTestStore(t, cfg)
	var builtIn int
	if err := second.db.QueryRow("SELECT built_in FROM devices WHERE id = ?", retiredID).Scan(&builtIn); err != nil {
		t.Fatalf("read retained device: %v", err)
	}
	if builtIn != 0 {
		t.Fatalf("retained device built_in=%d want 0", builtIn)
	}
	retained, ok := second.DeviceSnapshot(retiredID)
	if !ok {
		t.Fatal("retired default device was deleted")
	}
	if retainedPoint := findStationPoint(retained, point.ID); retainedPoint == nil || !retainedPoint.Custom {
		t.Fatalf("retired point was not retained as custom: %+v", retainedPoint)
	}
}

func TestSQLiteDoesNotPersistTickTelemetry(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	first := openSQLiteTestStore(t, cfg)
	point := &Point{ID: "tick_only_value", Name: "仅运行时波动", Type: "float", Value: 50.0, Auto: true, Min: f64(0), Max: f64(100)}
	if _, err := first.AddPoint(heatingStationDeviceID, point, "test"); err != nil {
		t.Fatalf("add auto point: %v", err)
	}
	cycles := 1000.0
	seconds := (math.Pi/2 - point.wave.Phase + 2*math.Pi*cycles) * point.wave.Period / (2 * math.Pi)
	first.Tick(time.Unix(0, int64(seconds*float64(time.Second))))
	if value, _ := first.PointValue(heatingStationDeviceID, point.ID); value == 50.0 {
		t.Fatal("tick did not change runtime value")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close first store: %v", err)
	}
	second := openSQLiteTestStore(t, cfg)
	if value, _ := second.PointValue(heatingStationDeviceID, point.ID); value != 50.0 {
		t.Fatalf("tick value was persisted: %v", value)
	}
}

func TestSQLiteUnavailableAndFailedWriteReturnErrors(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = t.TempDir()
	store := newStore(cfg)
	if err := store.OpenDatabase(); err == nil {
		t.Fatal("opening a directory as a SQLite database should fail")
	}

	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	store = openSQLiteTestStore(t, cfg)
	if err := store.db.Close(); err != nil {
		t.Fatalf("close raw database: %v", err)
	}
	before, _ := store.PointValue(heatingStationDeviceID, "m_026t_1")
	if _, err := store.SetPoint(heatingStationDeviceID, "m_026t_1", 62, "test", true); !errors.Is(err, errPointPersistence) {
		t.Fatalf("set point error=%v, want persistence error", err)
	}
	if after, _ := store.PointValue(heatingStationDeviceID, "m_026t_1"); after != before {
		t.Fatalf("point changed after failed SQLite transaction: before=%v after=%v", before, after)
	}
	device := &Device{ID: "failed-device", Name: "不应创建", Enabled: true, Mode: "auto", Fault: "none"}
	if err := store.AddDevice(device, "test"); !errors.Is(err, errPointPersistence) {
		t.Fatalf("add device error=%v, want persistence error", err)
	}
	if _, ok := store.DeviceSnapshot(device.ID); ok {
		t.Fatal("device was added in memory after SQLite transaction failed")
	}
}

func TestSQLiteConfiguresEveryConnection(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	store := openSQLiteTestStore(t, cfg)
	store.db.SetMaxIdleConns(0)

	var foreignKeys, busyTimeout int
	if err := store.db.QueryRow("PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatalf("read foreign_keys: %v", err)
	}
	if err := store.db.QueryRow("PRAGMA busy_timeout").Scan(&busyTimeout); err != nil {
		t.Fatalf("read busy_timeout: %v", err)
	}
	if foreignKeys != 1 || busyTimeout != 5000 {
		t.Fatalf("connection pragmas foreign_keys=%d busy_timeout=%d", foreignKeys, busyTimeout)
	}
}

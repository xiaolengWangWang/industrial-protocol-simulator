package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS devices (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    protocol TEXT NOT NULL,
    description TEXT NOT NULL,
    endpoint TEXT NOT NULL,
    endpoints_json TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    mode TEXT NOT NULL CHECK (mode IN ('auto', 'manual')),
    fault TEXT NOT NULL CHECK (fault IN ('none', 'offline', 'stale', 'noisy')),
    built_in INTEGER NOT NULL CHECK (built_in IN (0, 1)),
    updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS point_definitions (
    device_id TEXT NOT NULL,
    point_id TEXT NOT NULL,
    definition_json TEXT,
    value_json TEXT,
    deleted INTEGER NOT NULL DEFAULT 0 CHECK (deleted IN (0, 1)),
    updated_at TEXT NOT NULL,
    PRIMARY KEY (device_id, point_id),
    FOREIGN KEY (device_id) REFERENCES devices(id) ON DELETE CASCADE,
    CHECK ((deleted = 0 AND (definition_json IS NOT NULL OR value_json IS NOT NULL)) OR deleted = 1)
);`

type persistedDevice struct {
	device    *Device
	builtIn   bool
	updatedAt string
}

type persistedPoint struct {
	deviceID   string
	pointID    string
	definition sql.NullString
	value      sql.NullString
	deleted    bool
	updatedAt  string
}

func (store *Store) OpenDatabase() error {
	if store.databaseFile == "" {
		return nil
	}
	directory := filepath.Dir(store.databaseFile)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return fmt.Errorf("create sqlite directory: %w", err)
	}
	dsn := store.databaseFile + "?_foreign_keys=on&_busy_timeout=5000"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return fmt.Errorf("open sqlite database: %w", err)
	}
	keep := false
	defer func() {
		if !keep {
			_ = db.Close()
		}
	}()
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		return fmt.Errorf("open sqlite database: %w", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("enable sqlite foreign keys: %w", err)
	}
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		return fmt.Errorf("configure sqlite timeout: %w", err)
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if store.db != nil {
		return errors.New("sqlite database is already open")
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin sqlite migration: %w", err)
	}
	defer tx.Rollback()
	var schemaVersion int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&schemaVersion); err != nil {
		return fmt.Errorf("read sqlite schema version: %w", err)
	}
	if schemaVersion > 1 {
		return fmt.Errorf("sqlite schema version %d is newer than supported version 1", schemaVersion)
	}
	if _, err := tx.Exec(sqliteSchema); err != nil {
		return fmt.Errorf("create sqlite schema: %w", err)
	}
	if _, err := tx.Exec("PRAGMA user_version = 1"); err != nil {
		return fmt.Errorf("set sqlite schema version: %w", err)
	}
	if err := store.seedDefaultDevices(tx); err != nil {
		return err
	}
	if err := store.retainRetiredDefaultDevices(tx); err != nil {
		return err
	}
	if err := store.importLegacyPoints(tx, schemaVersion == 0); err != nil {
		return err
	}
	devices, err := readPersistedDevices(tx)
	if err != nil {
		return err
	}
	points, err := readPersistedPoints(tx)
	if err != nil {
		return err
	}
	workingDevices, workingByID, workingPoints, err := store.mergePersistedModel(devices, points)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit sqlite load: %w", err)
	}
	store.devices = workingDevices
	store.byID = workingByID
	store.points = workingPoints
	store.db = db
	store.recordEventLocked("info", "storage_load", "", "", "sqlite", fmt.Sprintf("已从 SQLite 恢复 %d 台设备", len(store.devices)))
	keep = true
	return nil
}

func (store *Store) Close() error {
	store.mu.Lock()
	db := store.db
	store.db = nil
	store.mu.Unlock()
	if db == nil {
		return nil
	}
	return db.Close()
}

func (store *Store) seedDefaultDevices(tx *sql.Tx) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, device := range store.devices {
		if _, ok := store.defaultDeviceIDs[device.ID]; !ok {
			continue
		}
		endpoints, err := json.Marshal(device.Endpoints)
		if err != nil {
			return fmt.Errorf("encode default device %s: %w", device.ID, err)
		}
		result, err := tx.Exec(`
INSERT INTO devices (id, name, protocol, description, endpoint, endpoints_json, enabled, mode, fault, built_in, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
ON CONFLICT(id) DO UPDATE SET
    name = excluded.name,
    protocol = excluded.protocol,
    description = excluded.description,
    endpoint = excluded.endpoint,
    endpoints_json = excluded.endpoints_json,
    built_in = 1,
    updated_at = excluded.updated_at
WHERE devices.built_in = 1`, device.ID, device.Name, device.Protocol, device.Description, device.Endpoint,
			string(endpoints), boolDatabaseValue(device.Enabled), device.Mode, device.Fault, now)
		if err != nil {
			return fmt.Errorf("merge default device %s: %w", device.ID, err)
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			return fmt.Errorf("default device %s conflicts with a custom device", device.ID)
		}
	}
	return nil
}

func (store *Store) retainRetiredDefaultDevices(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT id FROM devices WHERE built_in = 1")
	if err != nil {
		return fmt.Errorf("read default devices: %w", err)
	}
	var retired []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("scan default device: %w", err)
		}
		if _, exists := store.defaultDeviceIDs[id]; !exists {
			retired = append(retired, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("read default devices: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("read default devices: %w", err)
	}
	for _, id := range retired {
		if _, err := tx.Exec("UPDATE devices SET built_in = 0, updated_at = ? WHERE id = ? AND built_in = 1", databaseNow(), id); err != nil {
			return fmt.Errorf("retain retired default device %s: %w", id, err)
		}
	}
	return nil
}

func (store *Store) importLegacyPoints(tx *sql.Tx, firstOpen bool) error {
	if !firstOpen {
		return nil
	}
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM point_definitions WHERE device_id = ?", heatingStationDeviceID).Scan(&count); err != nil {
		return fmt.Errorf("check legacy point import: %w", err)
	}
	if count != 0 {
		return nil
	}
	points, _, found, err := readPointDefinitionsFile(store.pointsFile)
	if err != nil {
		return err
	}
	if !found {
		return nil
	}
	if store.byID[heatingStationDeviceID] == nil {
		return errors.New("heating station model missing")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	for _, point := range points {
		definition, err := json.Marshal(point)
		if err != nil {
			return fmt.Errorf("encode legacy point %s: %w", point.ID, err)
		}
		if _, err := tx.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, deleted, updated_at)
VALUES (?, ?, ?, 0, ?)`, heatingStationDeviceID, point.ID, string(definition), now); err != nil {
			return fmt.Errorf("import legacy point %s: %w", point.ID, err)
		}
	}
	return nil
}

func readPersistedDevices(tx *sql.Tx) ([]persistedDevice, error) {
	rows, err := tx.Query(`
SELECT id, name, protocol, description, endpoint, endpoints_json, enabled, mode, fault, built_in, updated_at
FROM devices ORDER BY built_in DESC, id`)
	if err != nil {
		return nil, fmt.Errorf("read sqlite devices: %w", err)
	}
	defer rows.Close()
	var result []persistedDevice
	for rows.Next() {
		device := &Device{}
		var endpointsJSON string
		var enabled, builtIn int
		var updatedAt string
		if err := rows.Scan(&device.ID, &device.Name, &device.Protocol, &device.Description, &device.Endpoint,
			&endpointsJSON, &enabled, &device.Mode, &device.Fault, &builtIn, &updatedAt); err != nil {
			return nil, fmt.Errorf("scan sqlite device: %w", err)
		}
		if enabled < 0 || enabled > 1 || builtIn < 0 || builtIn > 1 {
			return nil, fmt.Errorf("device %s has invalid boolean state", device.ID)
		}
		if _, err := time.Parse(time.RFC3339Nano, updatedAt); err != nil {
			return nil, fmt.Errorf("device %s has invalid updated_at: %w", device.ID, err)
		}
		if err := json.Unmarshal([]byte(endpointsJSON), &device.Endpoints); err != nil || device.Endpoints == nil {
			return nil, fmt.Errorf("device %s has invalid endpoints_json", device.ID)
		}
		device.Enabled = enabled == 1
		result = append(result, persistedDevice{device: device, builtIn: builtIn == 1, updatedAt: updatedAt})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read sqlite devices: %w", err)
	}
	return result, nil
}

func readPersistedPoints(tx *sql.Tx) ([]persistedPoint, error) {
	rows, err := tx.Query(`
	SELECT device_id, point_id, definition_json, value_json, deleted, updated_at
FROM point_definitions ORDER BY device_id, point_id`)
	if err != nil {
		return nil, fmt.Errorf("read sqlite point definitions: %w", err)
	}
	defer rows.Close()
	var result []persistedPoint
	for rows.Next() {
		var point persistedPoint
		var deleted int
		if err := rows.Scan(&point.deviceID, &point.pointID, &point.definition, &point.value, &deleted, &point.updatedAt); err != nil {
			return nil, fmt.Errorf("scan sqlite point definition: %w", err)
		}
		if deleted < 0 || deleted > 1 {
			return nil, fmt.Errorf("point %s/%s has invalid deleted state", point.deviceID, point.pointID)
		}
		if _, err := time.Parse(time.RFC3339Nano, point.updatedAt); err != nil {
			return nil, fmt.Errorf("point %s/%s has invalid updated_at: %w", point.deviceID, point.pointID, err)
		}
		point.deleted = deleted == 1
		result = append(result, point)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read sqlite point definitions: %w", err)
	}
	return result, nil
}

func (store *Store) mergePersistedModel(devices []persistedDevice, persistedPoints []persistedPoint) ([]*Device, map[string]*Device, map[string]map[string]*Point, error) {
	workingDevices := make([]*Device, 0, len(store.devices)+len(devices))
	workingByID := make(map[string]*Device, len(store.byID)+len(devices))
	workingPoints := make(map[string]map[string]*Point, len(store.points)+len(devices))
	persistedValues := make(map[string]struct{}, len(persistedPoints))
	for _, source := range store.devices {
		device := cloneDevice(source)
		workingDevices = append(workingDevices, device)
		workingByID[device.ID] = device
		workingPoints[device.ID] = pointMap(device.Points)
	}
	for _, persisted := range devices {
		if persisted.builtIn {
			device := workingByID[persisted.device.ID]
			if device == nil {
				return nil, nil, nil, fmt.Errorf("unknown built-in device %s in sqlite database", persisted.device.ID)
			}
			if persisted.device.Mode != "auto" && persisted.device.Mode != "manual" || !validFault(persisted.device.Fault) {
				return nil, nil, nil, fmt.Errorf("built-in device %s has invalid state", persisted.device.ID)
			}
			device.Enabled = persisted.device.Enabled
			device.Mode = persisted.device.Mode
			device.Fault = persisted.device.Fault
			continue
		}
		device := persisted.device
		if _, exists := workingByID[device.ID]; exists {
			return nil, nil, nil, fmt.Errorf("custom device %s conflicts with a default device", device.ID)
		}
		if err := prepareDevice(device); err != nil {
			return nil, nil, nil, fmt.Errorf("invalid persisted device %s: %w", device.ID, err)
		}
		workingDevices = append(workingDevices, device)
		workingByID[device.ID] = device
		workingPoints[device.ID] = make(map[string]*Point)
	}
	for _, persisted := range persistedPoints {
		device := workingByID[persisted.deviceID]
		if device == nil {
			return nil, nil, nil, fmt.Errorf("point %s references unknown device %s", persisted.pointID, persisted.deviceID)
		}
		current := workingPoints[persisted.deviceID][persisted.pointID]
		if persisted.deleted {
			if current != nil && !current.Custom {
				continue
			}
			if current != nil {
				index := pointIndex(device, persisted.pointID)
				device.Points = append(device.Points[:index], device.Points[index+1:]...)
				delete(workingPoints[persisted.deviceID], persisted.pointID)
			}
			continue
		}
		if current == nil && !persisted.definition.Valid {
			continue
		}
		if persisted.definition.Valid {
			point := &Point{}
			if err := json.Unmarshal([]byte(persisted.definition.String), point); err != nil {
				return nil, nil, nil, fmt.Errorf("decode point %s/%s: %w", persisted.deviceID, persisted.pointID, err)
			}
			if point.ID != persisted.pointID {
				return nil, nil, nil, fmt.Errorf("point key %s does not match definition id %s", persisted.pointID, point.ID)
			}
			if current != nil {
				if point.Custom && !current.Custom {
					return nil, nil, nil, fmt.Errorf("custom point %s/%s conflicts with a new built-in point", persisted.deviceID, persisted.pointID)
				}
				point.Custom = current.Custom
			} else if _, builtIn := store.defaultDeviceIDs[persisted.deviceID]; builtIn {
				if !point.Custom {
					continue
				}
			} else {
				point.Custom = true
			}
			if _, err := preparePointDefinition(point); err != nil {
				return nil, nil, nil, fmt.Errorf("invalid point %s/%s: %w", persisted.deviceID, persisted.pointID, err)
			}
			if err := validateUniqueProtocolAddresses(device.Points, point, persisted.pointID); err != nil {
				return nil, nil, nil, fmt.Errorf("invalid point %s/%s: %w", persisted.deviceID, persisted.pointID, err)
			}
			index := len(device.Points)
			if current != nil {
				index = pointIndex(device, persisted.pointID)
				device.Points[index] = point
			} else {
				device.Points = append(device.Points, point)
			}
			initializePointWave(point, index)
			workingPoints[persisted.deviceID][persisted.pointID] = point
			current = point
		}
		if persisted.value.Valid {
			if current == nil {
				return nil, nil, nil, fmt.Errorf("point value %s/%s has no definition", persisted.deviceID, persisted.pointID)
			}
			var value any
			if err := json.Unmarshal([]byte(persisted.value.String), &value); err != nil {
				return nil, nil, nil, fmt.Errorf("decode point value %s/%s: %w", persisted.deviceID, persisted.pointID, err)
			}
			normalized, err := normalizeValue(current, value)
			if err != nil {
				return nil, nil, nil, fmt.Errorf("invalid point value %s/%s: %w", persisted.deviceID, persisted.pointID, err)
			}
			current.Value = normalized
			current.UpdatedAt = time.Now()
		}
		if !persisted.definition.Valid && !persisted.value.Valid {
			return nil, nil, nil, fmt.Errorf("point %s/%s has no persisted data", persisted.deviceID, persisted.pointID)
		}
		persistedValues[persisted.deviceID+"\x00"+persisted.pointID] = struct{}{}
	}
	for _, device := range workingDevices {
		if device.ID == heatingStationDeviceID {
			now := time.Now()
			modePointIDs := []string{"m_plc_control_mode"}
			for zone := 1; zone <= heatingStationZones; zone++ {
				modePointIDs = append(modePointIDs, fmt.Sprintf("m_plc_control_mode_%d", zone))
			}
			for _, pointID := range modePointIDs {
				if _, exists := persistedValues[device.ID+"\x00"+pointID]; !exists {
					setStationInt(workingPoints[device.ID], pointID, boolInt(device.Mode == "auto"), now)
				}
			}
		}
		applyFaultLocked(device, device.Fault)
	}
	return workingDevices, workingByID, workingPoints, nil
}

func pointMap(points []*Point) map[string]*Point {
	result := make(map[string]*Point, len(points))
	for _, point := range points {
		result[point.ID] = point
	}
	return result
}

func (store *Store) persistDeviceInsertLocked(device *Device) error {
	if store.db == nil {
		return nil
	}
	endpoints, err := json.Marshal(device.Endpoints)
	if err != nil {
		return fmt.Errorf("%w: encode device: %v", errPointPersistence, err)
	}
	return store.persistenceTransactionLocked(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
INSERT INTO devices (id, name, protocol, description, endpoint, endpoints_json, enabled, mode, fault, built_in, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`, device.ID, device.Name, device.Protocol, device.Description,
			device.Endpoint, string(endpoints), boolDatabaseValue(device.Enabled), device.Mode, device.Fault, databaseNow())
		return err
	})
}

func (store *Store) persistDeviceAndPointValuesLocked(device *Device, points []*Point) error {
	if store.db == nil {
		return nil
	}
	values := make([]string, len(points))
	for index, point := range points {
		value, err := json.Marshal(point.Value)
		if err != nil {
			return fmt.Errorf("%w: encode point value: %v", errPointPersistence, err)
		}
		values[index] = string(value)
	}
	return store.persistenceTransactionLocked(func(tx *sql.Tx) error {
		result, err := tx.Exec(`
UPDATE devices SET enabled = ?, mode = ?, fault = ?, updated_at = ? WHERE id = ?`,
			boolDatabaseValue(device.Enabled), device.Mode, device.Fault, databaseNow(), device.ID)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			if err != nil {
				return err
			}
			return errors.New("device row not found")
		}
		for index, point := range points {
			if _, err := tx.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, value_json, deleted, updated_at)
VALUES (?, ?, NULL, ?, 0, ?)
ON CONFLICT(device_id, point_id) DO UPDATE SET
    value_json = excluded.value_json,
    deleted = 0,
	updated_at = excluded.updated_at`, device.ID, point.ID, values[index], databaseNow()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (store *Store) persistPointDefinitionLocked(deviceID string, point *Point) error {
	if store.db == nil {
		return nil
	}
	definition, err := json.Marshal(point)
	if err != nil {
		return fmt.Errorf("%w: encode point: %v", errPointPersistence, err)
	}
	return store.persistenceTransactionLocked(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, value_json, deleted, updated_at)
VALUES (?, ?, ?, NULL, 0, ?)
ON CONFLICT(device_id, point_id) DO UPDATE SET
    definition_json = excluded.definition_json,
    value_json = NULL,
    deleted = 0,
    updated_at = excluded.updated_at`, deviceID, point.ID, string(definition), databaseNow())
		return err
	})
}

func (store *Store) persistPointDeletionLocked(deviceID, pointID string) error {
	if store.db == nil {
		return nil
	}
	return store.persistenceTransactionLocked(func(tx *sql.Tx) error {
		_, err := tx.Exec(`
INSERT INTO point_definitions (device_id, point_id, definition_json, value_json, deleted, updated_at)
VALUES (?, ?, NULL, NULL, 1, ?)
ON CONFLICT(device_id, point_id) DO UPDATE SET
    definition_json = NULL,
    value_json = NULL,
    deleted = 1,
    updated_at = excluded.updated_at`, deviceID, pointID, databaseNow())
		return err
	})
}

func (store *Store) persistenceTransactionLocked(action func(*sql.Tx) error) error {
	tx, err := store.db.Begin()
	if err != nil {
		return fmt.Errorf("%w: begin sqlite transaction: %v", errPointPersistence, err)
	}
	defer tx.Rollback()
	if err := action(tx); err != nil {
		return fmt.Errorf("%w: sqlite transaction: %v", errPointPersistence, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: commit sqlite transaction: %v", errPointPersistence, err)
	}
	return nil
}

func boolDatabaseValue(value bool) int {
	if value {
		return 1
	}
	return 0
}

func databaseNow() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestVirtualDeviceProfileAddressesAreNativeAndUnique(t *testing.T) {
	profiles := map[string]string{
		"virtual-station-02": "modbus",
		"virtual-station-03": "s7",
		"virtual-station-04": "opcua",
		"virtual-station-05": "mqtt",
		"virtual-station-06": "http",
		"virtual-station-07": "modbus",
		"virtual-station-08": "s7",
		"virtual-station-09": "opcua",
		"virtual-station-10": "mqtt",
	}
	store := newStore(defaultConfig())
	for deviceID, profile := range profiles {
		device, ok := store.DeviceSnapshot(deviceID)
		if !ok {
			t.Fatalf("device %s missing", deviceID)
		}
		seen := make(map[string]string)
		writableMappings := 0
		var editable *Point
		for _, point := range device.Points {
			for protocol, address := range point.Address {
				if strings.Contains(address, "virtual.") {
					t.Fatalf("%s/%s %s still uses %q", deviceID, point.ID, protocol, address)
				}
			}
			expectedHTTP := "telemetry." + point.ID
			if point.Writable {
				expectedHTTP += " / control." + point.ID
			}
			if point.Address["http"] != expectedHTTP {
				t.Fatalf("%s/%s http=%q want %q", deviceID, point.ID, point.Address["http"], expectedHTTP)
			}
			if point.Type == "string" && profile != "http" {
				if address := point.Address[profile]; address != "" {
					t.Fatalf("%s/%s string has raw %s address %q", deviceID, point.ID, profile, address)
				}
				continue
			}

			address := point.Address[profile]
			if address == "" {
				t.Fatalf("%s/%s missing %s address", deviceID, point.ID, profile)
			}
			key := address
			switch profile {
			case "modbus":
				area, offset, _, valid := parseModbusPointAddress(address)
				if !valid {
					t.Fatalf("%s/%s invalid Modbus address %q", deviceID, point.ID, address)
				}
				key = fmt.Sprintf("%s:%d", area, offset)
				expectedArea := "IR"
				if point.Type == "boolean" {
					expectedArea = "DI"
					if point.Writable {
						expectedArea = "COIL"
					}
				} else if point.Writable {
					expectedArea = "HR"
				}
				if area != expectedArea {
					t.Fatalf("%s/%s area=%s want %s", deviceID, point.ID, area, expectedArea)
				}
			case "s7":
				parsed, valid := parseS7PointAddress(address)
				if !valid {
					t.Fatalf("%s/%s invalid S7 address %q", deviceID, point.ID, address)
				}
				key = fmt.Sprintf("%s:%d", parsed.kind, parsed.bitOffset)
				expectedKind := "REAL"
				if point.Type == "boolean" {
					expectedKind = "BOOL"
				}
				if parsed.kind != expectedKind {
					t.Fatalf("%s/%s kind=%s want %s", deviceID, point.ID, parsed.kind, expectedKind)
				}
			case "opcua":
				expected := fmt.Sprintf("ns=2;s=%s.%s", deviceID, point.ID)
				if address != expected {
					t.Fatalf("%s/%s opcua=%q want %q", deviceID, point.ID, address, expected)
				}
			case "mqtt":
				field := deviceID + "." + point.ID
				expected := "telemetry." + field
				if point.Writable {
					expected += " / command." + field
				}
				if address != expected {
					t.Fatalf("%s/%s mqtt=%q want %q", deviceID, point.ID, address, expected)
				}
			}
			if previous := seen[key]; previous != "" {
				t.Fatalf("%s duplicate %s address %q for %s and %s", deviceID, profile, key, previous, point.ID)
			}
			seen[key] = point.ID
			if point.Writable {
				writableMappings++
				if editable == nil {
					editable = point
				}
			}
		}
		if writableMappings == 0 {
			t.Fatalf("%s has no writable %s mappings", deviceID, profile)
		}
		replacement := clonePoint(editable)
		replacement.Name += "（编辑测试）"
		if _, err := store.UpdatePointDefinition(deviceID, editable.ID, replacement, "test"); err != nil {
			t.Fatalf("%s native %s point cannot be edited: %v", deviceID, profile, err)
		}
	}
}

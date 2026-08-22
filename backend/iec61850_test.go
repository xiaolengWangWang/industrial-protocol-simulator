package main

import (
	"strings"
	"testing"
)

func TestIEC61850ConfigAndPointMapping(t *testing.T) {
	cfg := defaultConfig()
	if cfg.IEC61850.Port != 8102 || cfg.IEC61850.IEDName != "HeatStationIED" || cfg.IEC61850.LogicalDevice != "LD0" {
		t.Fatalf("unexpected IEC 61850 defaults: %+v", cfg.IEC61850)
	}
	store := newStore(cfg)
	device, ok := store.DeviceSnapshot(iec61850DeviceID)
	if !ok || !strings.Contains(device.Endpoints["iec61850"], "HeatStationIEDLD0") {
		t.Fatalf("IEC 61850 endpoint missing: %+v", device.Endpoints)
	}
	for _, measurement := range iec61850Measurements {
		var address string
		for _, point := range device.Points {
			if point.ID == measurement.PointID {
				address = point.Address["iec61850"]
				break
			}
		}
		if !strings.Contains(address, "/GGIO1."+measurement.DataObject+".mag.f") || !strings.HasSuffix(address, "[MX]") {
			t.Fatalf("point %s IEC 61850 address=%q", measurement.PointID, address)
		}
	}
}

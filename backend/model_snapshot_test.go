package main

import "testing"

func TestDeviceSnapshotIsolated(t *testing.T) {
	store := newStore(defaultConfig())
	snapshot, ok := store.DeviceSnapshot(heatingStationDeviceID)
	if !ok {
		t.Fatal("heating-station missing")
	}
	point := findStationPoint(snapshot, "m_003t")
	if point == nil {
		t.Fatal("m_003t missing")
	}
	snapshot.Name = "changed"
	snapshot.Endpoints["http"] = "changed"
	point.Value = -1.0
	point.Address["database"] = "changed"
	point.DependsOn[0] = "changed"

	actual, _ := store.DeviceSnapshot(heatingStationDeviceID)
	actualPoint := findStationPoint(actual, "m_003t")
	if actual.Name == "changed" || actual.Endpoints["http"] == "changed" || actualPoint.Value == -1.0 || actualPoint.Address["database"] == "changed" || actualPoint.DependsOn[0] == "changed" {
		t.Fatal("snapshot mutation changed store state")
	}
	if _, ok := store.DeviceSnapshot("missing"); ok {
		t.Fatal("missing device reported as present")
	}
}

func BenchmarkDeviceSnapshot(b *testing.B) {
	store := newStore(defaultConfig())
	b.ReportAllocs()
	for b.Loop() {
		if _, ok := store.DeviceSnapshot(heatingStationDeviceID); !ok {
			b.Fatal("heating-station missing")
		}
	}
}

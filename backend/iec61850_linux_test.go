//go:build linux && cgo

package main

import (
	"context"
	"math"
	"net"
	"testing"
	"time"
)

func TestIEC61850MMSReadAndLiveUpdate(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()

	cfg := defaultConfig()
	cfg.IEC61850.ListenHost = "127.0.0.1"
	cfg.IEC61850.Port = port
	store := newStore(cfg)
	service, err := startIEC61850Server(context.Background(), cfg.IEC61850, store)
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()

	reference := iec61850ObjectReference(cfg.IEC61850, iec61850Measurements[0])
	initial, err := service.readFloat(reference)
	if err != nil || math.Abs(float64(initial-82)) > 0.001 {
		t.Fatalf("initial read value=%v err=%v", initial, err)
	}
	if _, err := store.SetPoint(iec61850DeviceID, "m_001t", 88.25, "test", false); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		actual, readErr := service.readFloat(reference)
		if readErr == nil && math.Abs(float64(actual-88.25)) < 0.001 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("IEC 61850 measurement did not reflect the live store value")
}

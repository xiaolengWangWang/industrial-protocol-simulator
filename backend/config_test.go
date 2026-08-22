package main

import (
	"strings"
	"testing"
)

func TestDefaultConfigUsesLoopback(t *testing.T) {
	cfg := defaultConfig()
	for name, address := range map[string]string{
		"web": cfg.Web.Listen, "modbus": cfg.Modbus.Listen, "s7": cfg.S7.Listen,
	} {
		if !strings.HasPrefix(address, "127.0.0.1:") {
			t.Fatalf("%s listens outside loopback by default: %s", name, address)
		}
	}
	if cfg.OPCUA.ListenHost != "127.0.0.1" || cfg.IEC61850.ListenHost != "127.0.0.1" {
		t.Fatalf("unexpected listen hosts: OPC UA=%s IEC 61850=%s", cfg.OPCUA.ListenHost, cfg.IEC61850.ListenHost)
	}
}

func TestMQTTBrokerRejectsURLCredentials(t *testing.T) {
	cfg := defaultConfig()
	cfg.MQTT.Broker = "tcp://user:password@127.0.0.1:1883"
	if err := cfg.validate(); err == nil {
		t.Fatal("MQTT Broker URL credentials should be rejected")
	}
}

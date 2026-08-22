package main

import (
	"encoding/binary"
	"math"
	"testing"
)

func TestDynamicProtocolPointAddresses(t *testing.T) {
	store := newStore(defaultConfig())
	store.mu.Lock()
	store.points[heatingStationDeviceID]["m_001t_n"].Address["modbus"] = "30101 / IR100 ×0.1"
	store.points[heatingStationDeviceID]["m_001opening_p"].Address["modbus"] = "HR100 ×0.1"
	store.points[heatingStationDeviceID]["m_002t_1"].Address["modbus"] = "40102 / HR101 ×0.1"
	store.points[heatingStationDeviceID]["m_valve_controltype"].Address["modbus"] = "00101 / Coil100"
	store.points[heatingStationDeviceID]["m_001sw"].Address["modbus"] = "10101 / DI100"
	store.points[heatingStationDeviceID]["m_001opening_p"].Address["s7"] = "DB1.DBD300 / REAL"
	store.points[heatingStationDeviceID]["m_002t_1"].Address["s7"] = "DB1.DBD304 / REAL"
	store.points[heatingStationDeviceID]["m_valve_controltype"].Address["s7"] = "DB1.DBX310.3 / BOOL"
	store.points[heatingStationDeviceID]["m_001sw"].Value = int64(1)
	store.mu.Unlock()

	modbus := &modbusServer{store: store}
	response, err := modbus.handlePDU([]byte{4, 0, 100, 0, 1})
	if err != nil || len(response) != 4 || binary.BigEndian.Uint16(response[2:]) != 815 {
		t.Fatalf("dynamic Modbus input read = %x, %v", response, err)
	}
	response, err = modbus.handlePDU([]byte{6, 0, 100, 1, 169})
	if err != nil || response[0] != 6 {
		t.Fatalf("dynamic Modbus holding write = %x, %v", response, err)
	}
	if value, _ := store.PointValue(modbusDeviceID, "m_001opening_p"); value != float64(42.5) {
		t.Fatalf("dynamic Modbus value = %#v", value)
	}
	if response, err = modbus.handlePDU([]byte{6, 0, 101, 0, 1}); err == nil || response[0] != 0x86 {
		t.Fatalf("read-only Modbus write = %x, %v", response, err)
	}
	if response, err = modbus.handlePDU([]byte{1, 0, 100, 0, 1}); err != nil || response[2]&1 == 0 {
		t.Fatalf("dynamic Modbus coil read = %x, %v", response, err)
	}
	if response, err = modbus.handlePDU([]byte{2, 0, 100, 0, 1}); err != nil || response[2]&1 == 0 {
		t.Fatalf("dynamic Modbus discrete read = %x, %v", response, err)
	}
	if response, err = modbus.handlePDU([]byte{5, 0, 100, 0, 0}); err != nil || response[0] != 5 {
		t.Fatalf("dynamic Modbus coil write = %x, %v", response, err)
	}
	if value, _ := store.PointValue(modbusDeviceID, "m_valve_controltype"); value != int64(0) {
		t.Fatalf("dynamic Modbus coil value = %#v", value)
	}
	if _, err = modbus.handlePDU([]byte{5, 0, 100, 0xff, 0}); err != nil {
		t.Fatalf("dynamic Modbus coil restore: %v", err)
	}
	if response, err = modbus.handlePDU([]byte{4, 0xff, 0xff, 0, 2}); err == nil || response[0] != 0x84 {
		t.Fatalf("out-of-range Modbus read = %x, %v", response, err)
	}

	s7 := &s7Server{store: store}
	realVariable := s7Variable{transport: 0x07, count: 1, db: 1, area: 0x84, bitOffset: 300 * 8}
	value, err := s7.readS7Variable(realVariable)
	if err != nil || math.Float32frombits(binary.BigEndian.Uint32(value)) != 42.5 {
		t.Fatalf("dynamic S7 REAL read = %x, %v", value, err)
	}
	writeValue := make([]byte, 4)
	binary.BigEndian.PutUint32(writeValue, math.Float32bits(55.5))
	if err := s7.writeS7Variable(realVariable, writeValue); err != nil {
		t.Fatalf("dynamic S7 REAL write: %v", err)
	}
	readOnly := s7Variable{transport: 0x07, count: 1, db: 1, area: 0x84, bitOffset: 304 * 8}
	if err := s7.writeS7Variable(readOnly, writeValue); err == nil {
		t.Fatal("read-only S7 REAL write succeeded")
	}
	boolVariable := s7Variable{transport: 0x01, count: 1, db: 1, area: 0x84, bitOffset: 310*8 + 3}
	if value, err = s7.readS7Variable(boolVariable); err != nil || value[0]&1 == 0 {
		t.Fatalf("dynamic S7 BOOL read = %x, %v", value, err)
	}
	if err := s7.writeS7Variable(boolVariable, []byte{0}); err != nil {
		t.Fatalf("dynamic S7 BOOL write: %v", err)
	}
	if value, _ := store.PointValue(s7DeviceID, "m_valve_controltype"); value != int64(0) {
		t.Fatalf("dynamic S7 BOOL value = %#v", value)
	}
	if _, err := s7.readS7Variable(s7Variable{transport: 0x07, count: 1, db: 1, area: 0x84, bitOffset: 400 * 8}); err == nil {
		t.Fatal("out-of-range S7 read succeeded")
	}
}

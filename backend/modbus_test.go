package main

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func TestModbusReadAndWrite(t *testing.T) {
	cfg := defaultConfig()
	cfg.PublicHost = "127.0.0.1"
	cfg.Modbus.Listen = "127.0.0.1:0"
	store := newStore(cfg)
	server, err := startModbusServer(context.Background(), cfg.Modbus, store)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	connection, err := net.DialTimeout("tcp", server.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	readResponse := modbusRoundTrip(t, connection, 1, []byte{3, 0, 0, 0, 1})
	if len(readResponse) != 4 || readResponse[0] != 3 || binary.BigEndian.Uint16(readResponse[2:4]) != 580 {
		t.Fatalf("unexpected read response: %x", readResponse)
	}
	writeResponse := modbusRoundTrip(t, connection, 2, []byte{6, 0, 0, 2, 238})
	if len(writeResponse) != 5 || writeResponse[0] != 6 {
		t.Fatalf("unexpected write response: %x", writeResponse)
	}
	value, ok := store.PointValue(modbusDeviceID, "m_026t_1")
	if !ok || value != float64(75) {
		t.Fatalf("m_026t_1 not updated: %#v", value)
	}
	coilResponse := modbusRoundTrip(t, connection, 3, []byte{5, 0, 0, 0, 0})
	if coilResponse[0] != 5 {
		t.Fatalf("unexpected coil response: %x", coilResponse)
	}
	pump, _ := store.PointValue(modbusDeviceID, "m_plc_control_mode")
	if pump != int64(0) {
		t.Fatalf("m_plc_control_mode not updated: %#v", pump)
	}
}

func modbusRoundTrip(t *testing.T, connection net.Conn, transaction uint16, pdu []byte) []byte {
	t.Helper()
	request := make([]byte, 7+len(pdu))
	binary.BigEndian.PutUint16(request[0:2], transaction)
	binary.BigEndian.PutUint16(request[4:6], uint16(len(pdu)+1))
	request[6] = 1
	copy(request[7:], pdu)
	if _, err := connection.Write(request); err != nil {
		t.Fatal(err)
	}
	header := make([]byte, 7)
	if _, err := io.ReadFull(connection, header); err != nil {
		t.Fatal(err)
	}
	length := int(binary.BigEndian.Uint16(header[4:6]))
	response := make([]byte, length-1)
	if _, err := io.ReadFull(connection, response); err != nil {
		t.Fatal(err)
	}
	return response
}

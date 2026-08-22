package main

import (
	"context"
	"encoding/binary"
	"io"
	"math"
	"net"
	"testing"
	"time"
)

func TestS7HandshakeReadWrite(t *testing.T) {
	cfg := defaultConfig()
	cfg.S7.Listen = "127.0.0.1:0"
	store := newStore(cfg)
	server, err := startS7Server(context.Background(), cfg.S7, store)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	connection, err := net.DialTimeout("tcp", server.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()

	cr := []byte{0x11, 0xE0, 0x00, 0x00, 0x00, 0x01, 0x00, 0xC1, 0x02, 0x01, 0x00, 0xC2, 0x02, 0x01, 0x02, 0xC0, 0x01, 0x0A}
	s7WriteFrame(t, connection, cr)
	cc := s7ReadFrame(t, connection)
	if len(cc) < 2 || cc[1] != 0xD0 {
		t.Fatalf("unexpected COTP confirm: %x", cc)
	}

	setup := append([]byte{0x02, 0xF0, 0x80}, s7Job(1, []byte{0xF0, 0, 0, 1, 0, 1, 0x03, 0xC0}, nil)...)
	s7WriteFrame(t, connection, setup)
	setupResponse := s7ReadFrame(t, connection)
	if len(setupResponse) < 16 || setupResponse[4] != 0x03 || setupResponse[15] != 0xF0 {
		t.Fatalf("unexpected setup response: %x", setupResponse)
	}

	item := []byte{0x12, 0x0A, 0x10, 0x07, 0x00, 0x01, 0x00, 0x01, 0x84, 0x00, 0x02, 0x00}
	read := append([]byte{0x02, 0xF0, 0x80}, s7Job(2, append([]byte{0x04, 0x01}, item...), nil)...)
	s7WriteFrame(t, connection, read)
	readResponse := s7ReadFrame(t, connection)
	s7Payload := readResponse[3:]
	paramLength := int(binary.BigEndian.Uint16(s7Payload[6:8]))
	dataOffset := 12 + paramLength
	if s7Payload[dataOffset] != 0xFF {
		t.Fatalf("read failed: %x", readResponse)
	}
	value := math.Float32frombits(binary.BigEndian.Uint32(s7Payload[dataOffset+4 : dataOffset+8]))
	if value != 58 {
		t.Fatalf("unexpected supply temperature setpoint: %v", value)
	}

	writeData := make([]byte, 8)
	writeData[1] = 0x04
	binary.BigEndian.PutUint16(writeData[2:4], 32)
	binary.BigEndian.PutUint32(writeData[4:8], math.Float32bits(62.5))
	write := append([]byte{0x02, 0xF0, 0x80}, s7Job(3, append([]byte{0x05, 0x01}, item...), writeData)...)
	s7WriteFrame(t, connection, write)
	writeResponse := s7ReadFrame(t, connection)
	writePayload := writeResponse[3:]
	paramLength = int(binary.BigEndian.Uint16(writePayload[6:8]))
	if writePayload[12+paramLength] != 0xFF {
		t.Fatalf("write failed: %x", writeResponse)
	}
	stored, _ := store.PointValue(s7DeviceID, "m_026t_1")
	if stored != float64(62.5) {
		t.Fatalf("m_026t_1 not updated: %#v", stored)
	}
}

func s7Job(reference uint16, parameters, data []byte) []byte {
	pdu := make([]byte, 10+len(parameters)+len(data))
	pdu[0], pdu[1] = 0x32, 0x01
	binary.BigEndian.PutUint16(pdu[4:6], reference)
	binary.BigEndian.PutUint16(pdu[6:8], uint16(len(parameters)))
	binary.BigEndian.PutUint16(pdu[8:10], uint16(len(data)))
	copy(pdu[10:], parameters)
	copy(pdu[10+len(parameters):], data)
	return pdu
}

func s7WriteFrame(t *testing.T, connection net.Conn, body []byte) {
	t.Helper()
	packet := make([]byte, 4+len(body))
	packet[0] = 3
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[4:], body)
	if _, err := connection.Write(packet); err != nil {
		t.Fatal(err)
	}
}

func s7ReadFrame(t *testing.T, connection net.Conn) []byte {
	t.Helper()
	header := make([]byte, 4)
	if _, err := io.ReadFull(connection, header); err != nil {
		t.Fatal(err)
	}
	length := int(binary.BigEndian.Uint16(header[2:4]))
	body := make([]byte, length-4)
	if _, err := io.ReadFull(connection, body); err != nil {
		t.Fatal(err)
	}
	return body
}

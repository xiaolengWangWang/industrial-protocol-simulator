package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	modbusDeviceID = heatingStationDeviceID
	modbusMaxPDU   = 253
)

type modbusServer struct {
	listener net.Listener
	store    *Store
	unitID   byte
	once     sync.Once
	wg       sync.WaitGroup
}

func startModbusServer(_ context.Context, cfg ModbusConfig, store *Store) (*modbusServer, error) {
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("Modbus TCP 监听 %s: %w", cfg.Listen, err)
	}
	server := &modbusServer{listener: listener, store: store, unitID: cfg.UnitID}
	server.wg.Add(1)
	go server.acceptLoop()
	log.Printf("Modbus TCP 设备已启动 endpoint=tcp://%s unit=%d", listener.Addr(), cfg.UnitID)
	return server, nil
}

func (server *modbusServer) Addr() net.Addr {
	return server.listener.Addr()
}

func (server *modbusServer) Close() error {
	var err error
	server.once.Do(func() {
		err = server.listener.Close()
	})
	server.wg.Wait()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (server *modbusServer) acceptLoop() {
	defer server.wg.Done()
	for {
		connection, err := server.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			server.store.RecordRequest(modbusDeviceID, "", 0, 0, err)
			continue
		}
		server.store.RecordConnection(modbusDeviceID, 1)
		server.wg.Add(1)
		go server.handleConnection(connection)
	}
}

func (server *modbusServer) handleConnection(connection net.Conn) {
	defer server.wg.Done()
	defer connection.Close()
	defer server.store.RecordConnection(modbusDeviceID, -1)
	if tcp, ok := connection.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(30 * time.Second)
	}
	for {
		header := make([]byte, 7)
		if err := connection.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			return
		}
		if _, err := io.ReadFull(connection, header); err != nil {
			if !errors.Is(err, io.EOF) && !isTimeout(err) {
				server.store.RecordRequest(modbusDeviceID, "", 0, 0, err)
			}
			return
		}
		transaction := binary.BigEndian.Uint16(header[0:2])
		protocol := binary.BigEndian.Uint16(header[2:4])
		length := int(binary.BigEndian.Uint16(header[4:6]))
		unitID := header[6]
		if protocol != 0 || length < 2 || length > modbusMaxPDU+1 {
			server.store.RecordRequest(modbusDeviceID, "", 7, 0, errors.New("invalid MBAP header"))
			return
		}
		pdu := make([]byte, length-1)
		if _, err := io.ReadFull(connection, pdu); err != nil {
			server.store.RecordRequest(modbusDeviceID, "", 7, 0, err)
			return
		}
		function := pdu[0]
		operation := "read"
		if function == 5 || function == 6 || function == 15 || function == 16 {
			operation = "write"
		}
		var response []byte
		var requestErr error
		switch {
		case unitID != server.unitID:
			response = modbusException(function, 0x0B)
			requestErr = errors.New("unit identifier unavailable")
		case !server.store.IsAvailable(modbusDeviceID):
			response = modbusException(function, 0x0B)
			requestErr = errors.New("device offline")
		default:
			response, requestErr = server.handlePDU(pdu)
		}
		if requestErr != nil && len(response) == 0 {
			response = modbusException(function, 0x04)
		}
		reply := make([]byte, 7+len(response))
		binary.BigEndian.PutUint16(reply[0:2], transaction)
		binary.BigEndian.PutUint16(reply[2:4], 0)
		binary.BigEndian.PutUint16(reply[4:6], uint16(len(response)+1))
		reply[6] = unitID
		copy(reply[7:], response)
		_ = connection.SetWriteDeadline(time.Now().Add(5 * time.Second))
		_, writeErr := connection.Write(reply)
		if writeErr != nil {
			server.store.RecordRequest(modbusDeviceID, operation, 7+len(pdu), 0, writeErr)
			return
		}
		server.store.RecordRequest(modbusDeviceID, operation, 7+len(pdu), len(reply), requestErr)
	}
}

func (server *modbusServer) handlePDU(pdu []byte) ([]byte, error) {
	if len(pdu) == 0 {
		return nil, errors.New("empty PDU")
	}
	function := pdu[0]
	switch function {
	case 1, 2:
		if len(pdu) != 5 {
			return modbusException(function, 0x03), errors.New("invalid bit read request")
		}
		address := binary.BigEndian.Uint16(pdu[1:3])
		quantity := binary.BigEndian.Uint16(pdu[3:5])
		if quantity < 1 || quantity > 2000 || uint32(address)+uint32(quantity) > 1<<16 {
			return modbusException(function, 0x02), errors.New("bit address out of range")
		}
		byteCount := int(quantity+7) / 8
		response := make([]byte, 2+byteCount)
		response[0], response[1] = function, byte(byteCount)
		for offset := uint16(0); offset < quantity; offset++ {
			var value bool
			if function == 1 {
				value = server.coil(address + offset)
			} else {
				value = server.discrete(address + offset)
			}
			if value {
				response[2+int(offset/8)] |= 1 << (offset % 8)
			}
		}
		return response, nil
	case 3, 4:
		if len(pdu) != 5 {
			return modbusException(function, 0x03), errors.New("invalid register read request")
		}
		address := binary.BigEndian.Uint16(pdu[1:3])
		quantity := binary.BigEndian.Uint16(pdu[3:5])
		if quantity < 1 || quantity > 125 || uint32(address)+uint32(quantity) > 1<<16 {
			return modbusException(function, 0x02), errors.New("register address out of range")
		}
		response := make([]byte, 2+int(quantity)*2)
		response[0], response[1] = function, byte(quantity*2)
		for offset := uint16(0); offset < quantity; offset++ {
			var value uint16
			if function == 3 {
				value = server.holdingRegister(address + offset)
			} else {
				value = server.inputRegister(address + offset)
			}
			binary.BigEndian.PutUint16(response[2+int(offset)*2:], value)
		}
		return response, nil
	case 5:
		if len(pdu) != 5 {
			return modbusException(function, 0x03), errors.New("invalid single coil write request")
		}
		address := binary.BigEndian.Uint16(pdu[1:3])
		raw := binary.BigEndian.Uint16(pdu[3:5])
		if raw != 0x0000 && raw != 0xFF00 {
			return modbusException(function, 0x03), errors.New("invalid coil value")
		}
		if err := server.writeCoil(address, raw == 0xFF00); err != nil {
			return modbusException(function, 0x02), err
		}
		return append([]byte(nil), pdu...), nil
	case 6:
		if len(pdu) != 5 {
			return modbusException(function, 0x03), errors.New("invalid single register write request")
		}
		address := binary.BigEndian.Uint16(pdu[1:3])
		value := binary.BigEndian.Uint16(pdu[3:5])
		if err := server.writeHolding(address, value); err != nil {
			return modbusException(function, 0x02), err
		}
		return append([]byte(nil), pdu...), nil
	case 15:
		if len(pdu) < 6 {
			return modbusException(function, 0x03), errors.New("invalid multiple coil write request")
		}
		address := binary.BigEndian.Uint16(pdu[1:3])
		quantity := binary.BigEndian.Uint16(pdu[3:5])
		byteCount := int(pdu[5])
		if quantity < 1 || quantity > 1968 || uint32(address)+uint32(quantity) > 1<<16 || byteCount != int(quantity+7)/8 || len(pdu) != 6+byteCount {
			return modbusException(function, 0x03), errors.New("invalid multiple coil payload")
		}
		for offset := uint16(0); offset < quantity; offset++ {
			point, _, ok := server.modbusPoint("COIL", address+offset)
			if !ok || !point.Writable {
				return modbusException(function, 0x02), errors.New("coil is read-only or unmapped")
			}
		}
		for offset := uint16(0); offset < quantity; offset++ {
			value := pdu[6+int(offset/8)]&(1<<(offset%8)) != 0
			if err := server.writeCoil(address+offset, value); err != nil {
				return modbusException(function, 0x04), err
			}
		}
		response := make([]byte, 5)
		response[0] = function
		copy(response[1:], pdu[1:5])
		return response, nil
	case 16:
		if len(pdu) < 6 {
			return modbusException(function, 0x03), errors.New("invalid multiple register write request")
		}
		address := binary.BigEndian.Uint16(pdu[1:3])
		quantity := binary.BigEndian.Uint16(pdu[3:5])
		byteCount := int(pdu[5])
		if quantity < 1 || quantity > 123 || uint32(address)+uint32(quantity) > 1<<16 || byteCount != int(quantity)*2 || len(pdu) != 6+byteCount {
			return modbusException(function, 0x03), errors.New("invalid multiple register payload")
		}
		for offset := uint16(0); offset < quantity; offset++ {
			point, _, ok := server.modbusPoint("HR", address+offset)
			if !ok || !point.Writable {
				return modbusException(function, 0x02), errors.New("holding register is read-only or unmapped")
			}
		}
		for index := uint16(0); index < quantity; index++ {
			offset := 6 + int(index)*2
			if err := server.writeHolding(address+index, binary.BigEndian.Uint16(pdu[offset:offset+2])); err != nil {
				return modbusException(function, 0x04), err
			}
		}
		response := make([]byte, 5)
		response[0] = function
		copy(response[1:], pdu[1:5])
		return response, nil
	default:
		return modbusException(function, 0x01), fmt.Errorf("unsupported function code %d", function)
	}
}

func modbusException(function, code byte) []byte {
	return []byte{function | 0x80, code}
}

func (server *modbusServer) holdingRegister(address uint16) uint16 {
	return server.modbusRegister("HR", address)
}

func (server *modbusServer) inputRegister(address uint16) uint16 {
	return server.modbusRegister("IR", address)
}

func (server *modbusServer) coil(address uint16) bool {
	return server.modbusBit("COIL", address)
}

func (server *modbusServer) discrete(address uint16) bool {
	return server.modbusBit("DI", address)
}

func (server *modbusServer) writeHolding(address, value uint16) error {
	point, factor, ok := server.modbusPoint("HR", address)
	if !ok || !point.Writable {
		return errors.New("holding register is read-only or unmapped")
	}
	_, err := server.store.SetPoint(modbusDeviceID, point.ID, float64(value)*factor, "modbus", true)
	return err
}

func (server *modbusServer) writeCoil(address uint16, value bool) error {
	point, _, ok := server.modbusPoint("COIL", address)
	if !ok || !point.Writable {
		return errors.New("coil is read-only or unmapped")
	}
	var input any = boolInt(value)
	if point.Type == "boolean" {
		input = value
	}
	_, err := server.store.SetPoint(modbusDeviceID, point.ID, input, "modbus", true)
	return err
}

func (server *modbusServer) modbusRegister(area string, address uint16) uint16 {
	point, factor, ok := server.modbusPoint(area, address)
	if !ok {
		return 0
	}
	number, err := toFloat(point.Value)
	if err != nil {
		return 0
	}
	return scaleUint16(number, 1/factor)
}

func (server *modbusServer) modbusBit(area string, address uint16) bool {
	point, _, ok := server.modbusPoint(area, address)
	if !ok {
		return false
	}
	if result, ok := point.Value.(bool); ok {
		return result
	}
	number, _ := toFloat(point.Value)
	return number >= 0.5
}

func (server *modbusServer) modbusPoint(area string, address uint16) (*Point, float64, bool) {
	device, ok := server.store.DeviceSnapshot(modbusDeviceID)
	if !ok {
		return nil, 0, false
	}
	for _, point := range device.Points {
		pointArea, pointAddress, factor, valid := parseModbusPointAddress(point.Address["modbus"])
		if valid && pointArea == area && pointAddress == address {
			return point, factor, true
		}
	}
	legacy := map[string]map[uint16]string{
		"COIL": {
			2: "m_003pump_controllable_1",
			3: "m_valve_controllable_1_1",
		},
		"DI": {
			0: "m_001sw",
			1: "m_001ss",
			2: "m_aclostalarm",
			3: "m_001com",
			4: "m_005safetyvalve_state_1",
		},
	}
	if pointID := legacy[area][address]; pointID != "" {
		for _, point := range device.Points {
			if point.ID == pointID {
				return point, 1, true
			}
		}
	}
	return nil, 0, false
}

func parseModbusPointAddress(value string) (string, uint16, float64, bool) {
	logical := ""
	if slash := strings.LastIndex(value, "/"); slash >= 0 {
		logical = strings.TrimSpace(value[:slash])
		value = value[slash+1:]
	}
	fields := strings.Fields(strings.ReplaceAll(strings.TrimSpace(value), "×", " ×"))
	if len(fields) < 1 || len(fields) > 2 {
		return "", 0, 0, false
	}
	token := strings.ToUpper(fields[0])
	area := ""
	for _, candidate := range []string{"COIL", "IR", "HR", "DI"} {
		if strings.HasPrefix(token, candidate) {
			area = candidate
			token = token[len(candidate):]
			break
		}
	}
	parsedAddress, err := strconv.ParseUint(token, 10, 16)
	if area == "" || err != nil {
		return "", 0, 0, false
	}
	factor := 1.0
	if len(fields) == 2 {
		multiplier := strings.TrimSpace(fields[1])
		number := strings.TrimPrefix(multiplier, "×")
		if number == multiplier && strings.HasPrefix(strings.ToUpper(multiplier), "X") {
			number = multiplier[1:]
		}
		if number == multiplier {
			return "", 0, 0, false
		}
		factor, err = strconv.ParseFloat(strings.TrimSpace(number), 64)
		if err != nil || factor <= 0 || math.IsInf(factor, 0) || math.IsNaN(factor) {
			return "", 0, 0, false
		}
	}
	if logical != "" {
		logicalAddress, logicalErr := strconv.ParseUint(logical, 10, 32)
		base := uint64(1)
		switch area {
		case "DI":
			base = 10001
		case "IR":
			base = 30001
		case "HR":
			base = 40001
		}
		if logicalErr != nil || logicalAddress != base+parsedAddress {
			return "", 0, 0, false
		}
	}
	return area, uint16(parsedAddress), factor, true
}

func scaleUint16(value, scale float64) uint16 {
	number := math.Round(value * scale)
	if number < 0 {
		return 0
	}
	if number > math.MaxUint16 {
		return math.MaxUint16
	}
	return uint16(number)
}

func isTimeout(err error) bool {
	var networkError net.Error
	return errors.As(err, &networkError) && networkError.Timeout()
}

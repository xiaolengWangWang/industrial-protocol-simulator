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
	s7DeviceID      = heatingStationDeviceID
	s7MaxPacketSize = 65535
)

type s7Server struct {
	listener net.Listener
	store    *Store
	rack     int
	slot     int
	once     sync.Once
	wg       sync.WaitGroup
}

type s7Variable struct {
	transport byte
	count     uint16
	db        uint16
	area      byte
	bitOffset uint32
}

func startS7Server(_ context.Context, cfg S7Config, store *Store) (*s7Server, error) {
	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return nil, fmt.Errorf("S7comm 监听 %s: %w", cfg.Listen, err)
	}
	server := &s7Server{listener: listener, store: store, rack: cfg.Rack, slot: cfg.Slot}
	server.wg.Add(1)
	go server.acceptLoop()
	log.Printf("S7comm 设备已启动 endpoint=s7://%s rack=%d slot=%d", listener.Addr(), cfg.Rack, cfg.Slot)
	return server, nil
}

func (server *s7Server) Addr() net.Addr {
	return server.listener.Addr()
}

func (server *s7Server) Close() error {
	var err error
	server.once.Do(func() { err = server.listener.Close() })
	server.wg.Wait()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (server *s7Server) acceptLoop() {
	defer server.wg.Done()
	for {
		connection, err := server.listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			server.store.RecordRequest(s7DeviceID, "", 0, 0, err)
			continue
		}
		server.store.RecordConnection(s7DeviceID, 1)
		server.wg.Add(1)
		go server.handleConnection(connection)
	}
}

func (server *s7Server) handleConnection(connection net.Conn) {
	defer server.wg.Done()
	defer connection.Close()
	defer server.store.RecordConnection(s7DeviceID, -1)
	if tcp, ok := connection.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(30 * time.Second)
	}
	_ = connection.SetReadDeadline(time.Now().Add(20 * time.Second))
	connectRequest, err := readTPKT(connection)
	if err != nil {
		server.store.RecordRequest(s7DeviceID, "", 0, 0, err)
		return
	}
	connectResponse, err := s7ConnectConfirm(connectRequest)
	if err != nil {
		server.store.RecordRequest(s7DeviceID, "", len(connectRequest)+4, 0, err)
		return
	}
	if err := writeTPKT(connection, connectResponse); err != nil {
		server.store.RecordRequest(s7DeviceID, "", len(connectRequest)+4, 0, err)
		return
	}
	server.store.RecordRequest(s7DeviceID, "", len(connectRequest)+4, len(connectResponse)+4, nil)

	for {
		_ = connection.SetReadDeadline(time.Now().Add(2 * time.Minute))
		body, err := readTPKT(connection)
		if err != nil {
			if !errors.Is(err, io.EOF) && !isTimeout(err) {
				server.store.RecordRequest(s7DeviceID, "", 0, 0, err)
			}
			return
		}
		if !server.store.IsAvailable(s7DeviceID) {
			server.store.RecordRequest(s7DeviceID, "", len(body)+4, 0, errors.New("device offline"))
			return
		}
		response, operation, requestErr := server.handleData(body)
		if len(response) == 0 {
			server.store.RecordRequest(s7DeviceID, operation, len(body)+4, 0, requestErr)
			return
		}
		if err := writeTPKT(connection, response); err != nil {
			server.store.RecordRequest(s7DeviceID, operation, len(body)+4, 0, err)
			return
		}
		server.store.RecordRequest(s7DeviceID, operation, len(body)+4, len(response)+4, requestErr)
	}
}

func readTPKT(reader io.Reader) ([]byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(reader, header); err != nil {
		return nil, err
	}
	if header[0] != 3 || header[1] != 0 {
		return nil, errors.New("invalid TPKT header")
	}
	length := int(binary.BigEndian.Uint16(header[2:4]))
	if length < 7 || length > s7MaxPacketSize {
		return nil, errors.New("invalid TPKT length")
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, err
	}
	return body, nil
}

func writeTPKT(writer net.Conn, body []byte) error {
	packet := make([]byte, 4+len(body))
	packet[0] = 3
	binary.BigEndian.PutUint16(packet[2:4], uint16(len(packet)))
	copy(packet[4:], body)
	_ = writer.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := writer.Write(packet)
	return err
}

func s7ConnectConfirm(request []byte) ([]byte, error) {
	if len(request) < 7 || request[1] != 0xE0 {
		return nil, errors.New("expected COTP connection request")
	}
	sourceReference := append([]byte(nil), request[4:6]...)
	parameters := parseCOTPParameters(request[7:])
	responseParameters := make([]byte, 0, 11)
	if value := parameters[0xC0]; len(value) > 0 {
		responseParameters = append(responseParameters, 0xC0, byte(len(value)))
		responseParameters = append(responseParameters, value...)
	} else {
		responseParameters = append(responseParameters, 0xC0, 0x01, 0x0A)
	}
	if value := parameters[0xC2]; len(value) > 0 {
		responseParameters = append(responseParameters, 0xC1, byte(len(value)))
		responseParameters = append(responseParameters, value...)
	}
	if value := parameters[0xC1]; len(value) > 0 {
		responseParameters = append(responseParameters, 0xC2, byte(len(value)))
		responseParameters = append(responseParameters, value...)
	}
	response := make([]byte, 7, 7+len(responseParameters))
	response[0] = byte(6 + len(responseParameters))
	response[1] = 0xD0
	copy(response[2:4], sourceReference)
	response[4], response[5], response[6] = 0x00, 0x01, 0x00
	response = append(response, responseParameters...)
	return response, nil
}

func parseCOTPParameters(data []byte) map[byte][]byte {
	result := make(map[byte][]byte)
	for len(data) >= 2 {
		code, length := data[0], int(data[1])
		data = data[2:]
		if length > len(data) {
			break
		}
		result[code] = append([]byte(nil), data[:length]...)
		data = data[length:]
	}
	return result
}

func (server *s7Server) handleData(body []byte) ([]byte, string, error) {
	if len(body) < 13 || body[0] != 0x02 || body[1] != 0xF0 || body[2] != 0x80 {
		return nil, "", errors.New("invalid COTP data frame")
	}
	request := body[3:]
	if len(request) < 10 || request[0] != 0x32 || request[1] != 0x01 {
		return nil, "", errors.New("invalid S7 job header")
	}
	pduReference := binary.BigEndian.Uint16(request[4:6])
	parameterLength := int(binary.BigEndian.Uint16(request[6:8]))
	dataLength := int(binary.BigEndian.Uint16(request[8:10]))
	if parameterLength < 1 || 10+parameterLength+dataLength > len(request) {
		return nil, "", errors.New("invalid S7 PDU lengths")
	}
	parameters := request[10 : 10+parameterLength]
	data := request[10+parameterLength : 10+parameterLength+dataLength]
	switch parameters[0] {
	case 0xF0:
		if len(parameters) != 8 {
			return server.s7ErrorResponse(pduReference, 0x81, 0x04), "", errors.New("invalid setup communication request")
		}
		responseParameters := append([]byte(nil), parameters...)
		if binary.BigEndian.Uint16(responseParameters[6:8]) > 960 {
			binary.BigEndian.PutUint16(responseParameters[6:8], 960)
		}
		return buildS7Response(pduReference, responseParameters, nil, 0, 0), "", nil
	case 0x04:
		responseParameters, responseData, err := server.handleReadVariables(parameters)
		return buildS7Response(pduReference, responseParameters, responseData, 0, 0), "read", err
	case 0x05:
		responseParameters, responseData, err := server.handleWriteVariables(parameters, data)
		return buildS7Response(pduReference, responseParameters, responseData, 0, 0), "write", err
	default:
		return server.s7ErrorResponse(pduReference, 0x81, 0x04), "", fmt.Errorf("unsupported S7 function 0x%02x", parameters[0])
	}
}

func (server *s7Server) handleReadVariables(parameters []byte) ([]byte, []byte, error) {
	if len(parameters) < 2 {
		return []byte{0x04, 0}, nil, errors.New("invalid read parameters")
	}
	count := int(parameters[1])
	if count < 1 || count > 20 || len(parameters) != 2+12*count {
		return []byte{0x04, 0}, nil, errors.New("invalid read item count")
	}
	responseParameters := []byte{0x04, byte(count)}
	responseData := make([]byte, 0)
	var firstErr error
	for index := 0; index < count; index++ {
		item := parameters[2+index*12 : 2+(index+1)*12]
		variable, err := parseS7Variable(item)
		var value []byte
		if err == nil {
			value, err = server.readS7Variable(variable)
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			responseData = append(responseData, 0x05, 0x00, 0x00, 0x00)
			continue
		}
		transport := byte(0x04)
		lengthBits := uint16(len(value) * 8)
		if variable.transport == 0x01 {
			transport = 0x03
			lengthBits = variable.count
		}
		responseData = append(responseData, 0xFF, transport, byte(lengthBits>>8), byte(lengthBits))
		responseData = append(responseData, value...)
		if len(value)%2 != 0 && index < count-1 {
			responseData = append(responseData, 0)
		}
	}
	return responseParameters, responseData, firstErr
}

func (server *s7Server) handleWriteVariables(parameters, data []byte) ([]byte, []byte, error) {
	if len(parameters) < 2 {
		return []byte{0x05, 0}, nil, errors.New("invalid write parameters")
	}
	count := int(parameters[1])
	if count < 1 || count > 20 || len(parameters) != 2+12*count {
		return []byte{0x05, 0}, nil, errors.New("invalid write item count")
	}
	responseParameters := []byte{0x05, byte(count)}
	responseData := make([]byte, 0, count)
	offset := 0
	var firstErr error
	for index := 0; index < count; index++ {
		item := parameters[2+index*12 : 2+(index+1)*12]
		variable, err := parseS7Variable(item)
		if err == nil {
			if offset+4 > len(data) {
				err = errors.New("truncated write data")
			} else {
				transport := data[offset+1]
				lengthBits := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
				byteLength := (lengthBits + 7) / 8
				if transport != 0x03 && transport != 0x04 {
					err = errors.New("unsupported write transport")
				} else if offset+4+byteLength > len(data) {
					err = errors.New("truncated write value")
				} else {
					value := data[offset+4 : offset+4+byteLength]
					err = server.writeS7Variable(variable, value)
					offset += 4 + byteLength
					if byteLength%2 != 0 && index < count-1 {
						offset++
					}
				}
			}
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			responseData = append(responseData, 0x05)
		} else {
			responseData = append(responseData, 0xFF)
		}
	}
	return responseParameters, responseData, firstErr
}

func parseS7Variable(item []byte) (s7Variable, error) {
	if len(item) != 12 || item[0] != 0x12 || item[1] != 0x0A || item[2] != 0x10 {
		return s7Variable{}, errors.New("unsupported S7 variable specification")
	}
	variable := s7Variable{
		transport: item[3],
		count:     binary.BigEndian.Uint16(item[4:6]),
		db:        binary.BigEndian.Uint16(item[6:8]),
		area:      item[8],
		bitOffset: uint32(item[9])<<16 | uint32(item[10])<<8 | uint32(item[11]),
	}
	if variable.count == 0 {
		return s7Variable{}, errors.New("zero-length S7 variable")
	}
	if variable.area != 0x84 || variable.db != 1 {
		return s7Variable{}, errors.New("only DB1 is available")
	}
	return variable, nil
}

func (server *s7Server) readS7Variable(variable s7Variable) ([]byte, error) {
	memory := server.s7Memory()
	if variable.transport == 0x01 {
		if variable.bitOffset+uint32(variable.count) > uint32(len(memory)*8) {
			return nil, errors.New("S7 bit address out of range")
		}
		result := make([]byte, (int(variable.count)+7)/8)
		for index := uint16(0); index < variable.count; index++ {
			sourceBit := variable.bitOffset + uint32(index)
			if memory[sourceBit/8]&(1<<(sourceBit%8)) != 0 {
				result[index/8] |= 1 << (index % 8)
			}
		}
		return result, nil
	}
	byteLength, err := s7ByteLength(variable.transport, variable.count)
	if err != nil {
		return nil, err
	}
	start := int(variable.bitOffset / 8)
	if variable.bitOffset%8 != 0 || start+byteLength > len(memory) {
		return nil, errors.New("S7 byte address out of range")
	}
	return append([]byte(nil), memory[start:start+byteLength]...), nil
}

func (server *s7Server) writeS7Variable(variable s7Variable, value []byte) error {
	if variable.transport == 0x01 && variable.count == 1 {
		if point, ok := server.s7Point("BOOL", variable.bitOffset); ok {
			if !point.Writable {
				return errors.New("S7 address is read-only or unmapped")
			}
			bit := len(value) > 0 && value[0]&1 != 0
			var input any = boolInt(bit)
			if point.Type == "boolean" {
				input = bit
			}
			_, err := server.store.SetPoint(s7DeviceID, point.ID, input, "s7", true)
			return err
		}
	}
	if variable.transport == 0x01 && variable.count == 1 && variable.bitOffset >= 640 && variable.bitOffset <= 643 {
		mapping := map[uint32]string{
			640: "m_plc_control_mode",
			641: "m_valve_controltype_1",
			642: "m_003pump_controllable_1",
			643: "m_valve_controllable_1_1",
		}
		_, err := server.store.SetPoint(s7DeviceID, mapping[variable.bitOffset], boolInt(len(value) > 0 && value[0]&1 != 0), "s7", true)
		return err
	}
	if len(value) == 4 {
		point, ok := server.s7Point("REAL", variable.bitOffset)
		if !ok || !point.Writable {
			return errors.New("S7 address is read-only or unmapped")
		}
		number := math.Float32frombits(binary.BigEndian.Uint32(value))
		_, err := server.store.SetPoint(s7DeviceID, point.ID, float64(number), "s7", true)
		return err
	}
	return errors.New("S7 address is read-only or unmapped")
}

func s7ByteLength(transport byte, count uint16) (int, error) {
	switch transport {
	case 0x02:
		return int(count), nil
	case 0x04, 0x05:
		return int(count) * 2, nil
	case 0x06, 0x07:
		return int(count) * 4, nil
	default:
		return 0, fmt.Errorf("unsupported S7 transport 0x%02x", transport)
	}
}

func (server *s7Server) s7Memory() []byte {
	memory := make([]byte, 256)
	if server.pointBool("m_plc_control_mode") {
		memory[80] |= 1
	}
	if server.pointBool("m_valve_controltype_1") {
		memory[80] |= 2
	}
	if server.pointBool("m_001sw") || server.pointBool("m_001ss") {
		memory[80] |= 4
	}
	if server.pointBool("m_001com") {
		memory[80] |= 8
	}
	device, ok := server.store.DeviceSnapshot(s7DeviceID)
	if !ok {
		return memory
	}
	seenReal := make(map[uint32]bool)
	seenBool := make(map[uint32]bool)
	for _, point := range device.Points {
		address, valid := parseS7PointAddress(point.Address["s7"])
		if !valid {
			continue
		}
		byteOffset := int(address.bitOffset / 8)
		if address.kind == "REAL" {
			if seenReal[address.bitOffset] {
				continue
			}
			seenReal[address.bitOffset] = true
			if byteOffset+4 > len(memory) {
				memory = append(memory, make([]byte, byteOffset+4-len(memory))...)
			}
			number, err := toFloat(point.Value)
			if err == nil {
				binary.BigEndian.PutUint32(memory[byteOffset:byteOffset+4], math.Float32bits(float32(number)))
			}
			continue
		}
		if seenBool[address.bitOffset] {
			continue
		}
		seenBool[address.bitOffset] = true
		if byteOffset+1 > len(memory) {
			memory = append(memory, make([]byte, byteOffset+1-len(memory))...)
		}
		mask := byte(1 << (address.bitOffset % 8))
		memory[byteOffset] &^= mask
		if pointValueBool(point.Value) {
			memory[byteOffset] |= mask
		}
	}
	return memory
}

type s7PointAddress struct {
	kind      string
	bitOffset uint32
}

func (server *s7Server) s7Point(kind string, bitOffset uint32) (*Point, bool) {
	device, ok := server.store.DeviceSnapshot(s7DeviceID)
	if !ok {
		return nil, false
	}
	for _, point := range device.Points {
		address, valid := parseS7PointAddress(point.Address["s7"])
		if valid && address.kind == kind && address.bitOffset == bitOffset {
			return point, true
		}
	}
	return nil, false
}

func parseS7PointAddress(value string) (s7PointAddress, bool) {
	parts := strings.SplitN(value, "/", 2)
	address := strings.ToUpper(strings.TrimSpace(parts[0]))
	typeName := ""
	if len(parts) == 2 {
		fields := strings.Fields(strings.ToUpper(strings.TrimSpace(parts[1])))
		if len(fields) == 0 {
			return s7PointAddress{}, false
		}
		typeName = fields[0]
	}
	const maxBitOffset = 1<<24 - 1
	if strings.HasPrefix(address, "DB1.DBD") {
		byteOffset, err := strconv.ParseUint(address[len("DB1.DBD"):], 10, 32)
		if err != nil || byteOffset*8 > maxBitOffset || typeName != "" && typeName != "REAL" {
			return s7PointAddress{}, false
		}
		return s7PointAddress{kind: "REAL", bitOffset: uint32(byteOffset * 8)}, true
	}
	if strings.HasPrefix(address, "DB1.DBX") {
		byteAndBit := strings.Split(address[len("DB1.DBX"):], ".")
		if len(byteAndBit) != 2 || typeName != "" && typeName != "BOOL" {
			return s7PointAddress{}, false
		}
		byteOffset, byteErr := strconv.ParseUint(byteAndBit[0], 10, 32)
		bit, bitErr := strconv.ParseUint(byteAndBit[1], 10, 3)
		if byteErr != nil || bitErr != nil || bit > 7 || byteOffset*8+bit > maxBitOffset {
			return s7PointAddress{}, false
		}
		return s7PointAddress{kind: "BOOL", bitOffset: uint32(byteOffset*8 + bit)}, true
	}
	return s7PointAddress{}, false
}

func pointValueBool(value any) bool {
	if result, ok := value.(bool); ok {
		return result
	}
	number, _ := toFloat(value)
	return number >= 0.5
}

func (server *s7Server) pointFloat(id string) float64 {
	value, _ := server.store.PointValue(s7DeviceID, id)
	number, _ := toFloat(value)
	return number
}

func (server *s7Server) pointBool(id string) bool {
	value, _ := server.store.PointValue(s7DeviceID, id)
	if result, ok := value.(bool); ok {
		return result
	}
	number, _ := toFloat(value)
	return number >= 0.5
}

func clamp(value, minimum, maximum float64) float64 {
	if value < minimum {
		return minimum
	}
	if value > maximum {
		return maximum
	}
	return value
}

func buildS7Response(pduReference uint16, parameters, data []byte, errorClass, errorCode byte) []byte {
	s7 := make([]byte, 12+len(parameters)+len(data))
	s7[0], s7[1] = 0x32, 0x03
	binary.BigEndian.PutUint16(s7[4:6], pduReference)
	binary.BigEndian.PutUint16(s7[6:8], uint16(len(parameters)))
	binary.BigEndian.PutUint16(s7[8:10], uint16(len(data)))
	s7[10], s7[11] = errorClass, errorCode
	copy(s7[12:], parameters)
	copy(s7[12+len(parameters):], data)
	return append([]byte{0x02, 0xF0, 0x80}, s7...)
}

func (server *s7Server) s7ErrorResponse(reference uint16, class, code byte) []byte {
	return buildS7Response(reference, nil, nil, class, code)
}

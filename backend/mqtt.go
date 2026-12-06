package main

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const mqttDeviceID = heatingStationDeviceID

var errMQTTDeviceUnavailable = errors.New("MQTT device unavailable")

type mqttDeviceService struct {
	cfg       MQTTConfig
	store     *Store
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	connMu    sync.Mutex
	conn      net.Conn
	closeOnce sync.Once
}

func startMQTTDevice(parent context.Context, cfg MQTTConfig, store *Store) (*mqttDeviceService, error) {
	ctx, cancel := context.WithCancel(parent)
	service := &mqttDeviceService{cfg: cfg, store: store, cancel: cancel}
	service.wg.Add(1)
	go service.run(ctx)
	store.AddEvent("info", "protocol", mqttDeviceID, "", "mqtt", "MQTT 模拟设备已启动，等待连接 "+cfg.Broker)
	log.Printf("MQTT 模拟设备连接 %s，发布 %s，订阅 %s", cfg.Broker, cfg.PublishTopic, cfg.CommandTopic)
	return service, nil
}

func (service *mqttDeviceService) run(ctx context.Context) {
	defer service.wg.Done()
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		if !service.store.IsAvailable(mqttDeviceID) {
			if !waitContext(ctx, time.Second) {
				return
			}
			continue
		}
		conn, err := service.connect(ctx)
		if err != nil {
			service.store.RecordRequest(mqttDeviceID, "message", 0, 0, err)
			if !waitContext(ctx, backoff) {
				return
			}
			if backoff < 10*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		service.setConn(conn)
		service.store.RecordConnection(mqttDeviceID, 1)
		service.store.AddEvent("info", "connection", mqttDeviceID, "", "mqtt", "已连接 MQTT Broker")
		err = service.serveConnection(ctx, conn)
		_ = conn.Close()
		service.clearConn(conn)
		service.store.RecordConnection(mqttDeviceID, -1)
		if err != nil && ctx.Err() == nil && !errors.Is(err, errMQTTDeviceUnavailable) {
			service.store.RecordRequest(mqttDeviceID, "message", 0, 0, err)
		}
		if !waitContext(ctx, time.Second) {
			return
		}
	}
}

func (service *mqttDeviceService) connect(ctx context.Context) (net.Conn, error) {
	broker, err := url.Parse(service.cfg.Broker)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	if broker.Scheme == "mqtts" || broker.Scheme == "tls" {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: broker.Hostname()}}
		conn, err = tlsDialer.DialContext(ctx, "tcp", broker.Host)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", broker.Host)
	}
	if err != nil {
		return nil, fmt.Errorf("connect broker: %w", err)
	}
	closeWithError := func(err error) (net.Conn, error) {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	username := ""
	password := ""
	if service.cfg.UsernameEnv != "" {
		username = os.Getenv(service.cfg.UsernameEnv)
	}
	if service.cfg.PasswordEnv != "" {
		password = os.Getenv(service.cfg.PasswordEnv)
	}
	if err := writeMQTTConnect(conn, service.cfg.ClientID, username, password); err != nil {
		return closeWithError(fmt.Errorf("send CONNECT: %w", err))
	}
	header, body, _, err := readMQTTPacket(conn)
	if err != nil {
		return closeWithError(fmt.Errorf("read CONNACK: %w", err))
	}
	if header>>4 != 2 || len(body) != 2 || body[1] != 0 {
		return closeWithError(fmt.Errorf("broker rejected CONNECT: %x", body))
	}
	if err := writeMQTTSubscribe(conn, 1, service.cfg.CommandTopic); err != nil {
		return closeWithError(fmt.Errorf("send SUBSCRIBE: %w", err))
	}
	header, body, _, err = readMQTTPacket(conn)
	if err != nil {
		return closeWithError(fmt.Errorf("read SUBACK: %w", err))
	}
	if header>>4 != 9 || len(body) < 3 || body[2] == 0x80 {
		return closeWithError(fmt.Errorf("broker rejected SUBSCRIBE: %x", body))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

type mqttIncoming struct {
	header byte
	body   []byte
	bytes  int
	err    error
}

func (service *mqttDeviceService) serveConnection(ctx context.Context, conn net.Conn) error {
	incoming := make(chan mqttIncoming, 1)
	go func() {
		for {
			header, body, count, err := readMQTTPacket(conn)
			select {
			case incoming <- mqttIncoming{header: header, body: body, bytes: count, err: err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	poll := time.NewTicker(250 * time.Millisecond)
	ping := time.NewTicker(15 * time.Second)
	defer poll.Stop()
	defer ping.Stop()
	var lastPublished time.Time
	var sequence uint64
	for {
		select {
		case <-ctx.Done():
			return nil
		case packet := <-incoming:
			if packet.err != nil {
				return packet.err
			}
			switch packet.header >> 4 {
			case 3:
				service.handlePublish(packet.header, packet.body, packet.bytes)
			case 13:
				// PINGRESP
			}
		case now := <-poll.C:
			if !service.store.IsAvailable(mqttDeviceID) {
				return errMQTTDeviceUnavailable
			}
			interval := service.reportInterval()
			if lastPublished.IsZero() || now.Sub(lastPublished) >= interval {
				sequence++
				payload, err := service.telemetryPayload(now, sequence)
				if err != nil {
					service.store.RecordRequest(mqttDeviceID, "message", 0, 0, err)
					continue
				}
				if err := writeMQTTPublish(conn, service.cfg.PublishTopic, payload); err != nil {
					return err
				}
				lastPublished = now
				service.store.RecordRequest(mqttDeviceID, "message", 0, len(payload), nil)
			}
		case <-ping.C:
			if err := writeMQTTPacket(conn, 0xC0, nil); err != nil {
				return err
			}
		}
	}
}

func (service *mqttDeviceService) reportInterval() time.Duration {
	value, ok := service.store.PointValue(mqttDeviceID, "report_interval")
	if !ok {
		return 2 * time.Second
	}
	seconds, err := toFloat(value)
	if err != nil || seconds < 1 {
		return 2 * time.Second
	}
	return time.Duration(seconds * float64(time.Second))
}

func parseMQTTPointAddress(address, fallback string) (telemetry, command string) {
	telemetry, command = fallback, fallback
	for _, field := range strings.Split(address, "/") {
		field = strings.TrimSpace(field)
		if alias, ok := strings.CutPrefix(field, "telemetry."); ok {
			if alias = strings.TrimSpace(alias); alias != "" {
				telemetry = alias
			}
		}
		if alias, ok := strings.CutPrefix(field, "command."); ok {
			if alias = strings.TrimSpace(alias); alias != "" {
				command = alias
			}
		}
	}
	return telemetry, command
}

func mqttCommandPointIDs(points []*Point) map[string]string {
	aliases := make(map[string]string, len(points))
	for _, point := range points {
		if point != nil {
			aliases[point.ID] = point.ID
		}
	}
	for _, point := range points {
		if point == nil {
			continue
		}
		_, alias := parseMQTTPointAddress(point.Address["mqtt"], point.ID)
		if _, exists := aliases[alias]; !exists {
			aliases[alias] = point.ID
		}
	}
	return aliases
}

func (service *mqttDeviceService) telemetryPayload(now time.Time, sequence uint64) ([]byte, error) {
	device, ok := service.store.DeviceSnapshot(mqttDeviceID)
	if !ok {
		return nil, errors.New("MQTT device model missing")
	}
	telemetry := make(map[string]any, len(device.Points))
	quality := "good"
	for _, point := range device.Points {
		if point.ID == "report_interval" {
			continue
		}
		key, _ := parseMQTTPointAddress(point.Address["mqtt"], point.ID)
		if _, duplicate := telemetry[key]; !duplicate {
			telemetry[key] = point.Value
		}
		if point.Quality != "good" {
			quality = point.Quality
		}
	}
	return json.Marshal(map[string]any{
		"device_id": mqttDeviceID,
		"timestamp": now.UTC().Format(time.RFC3339Nano),
		"sequence":  sequence,
		"quality":   quality,
		"telemetry": telemetry,
	})
}

func (service *mqttDeviceService) handlePublish(header byte, body []byte, bytesIn int) {
	if len(body) < 2 {
		service.store.RecordRequest(mqttDeviceID, "write", bytesIn, 0, errors.New("MQTT PUBLISH missing topic"))
		return
	}
	topicLength := int(binary.BigEndian.Uint16(body[:2]))
	if len(body) < 2+topicLength {
		service.store.RecordRequest(mqttDeviceID, "write", bytesIn, 0, errors.New("MQTT PUBLISH invalid topic length"))
		return
	}
	topic := string(body[2 : 2+topicLength])
	offset := 2 + topicLength
	qos := (header >> 1) & 0x03
	if qos > 0 {
		if len(body) < offset+2 {
			service.store.RecordRequest(mqttDeviceID, "write", bytesIn, 0, errors.New("MQTT PUBLISH missing packet id"))
			return
		}
		offset += 2
	}
	if topic != service.cfg.CommandTopic {
		return
	}
	decoder := json.NewDecoder(strings.NewReader(string(body[offset:])))
	decoder.UseNumber()
	var command map[string]any
	if err := decoder.Decode(&command); err != nil {
		service.store.RecordRequest(mqttDeviceID, "write", bytesIn, 0, fmt.Errorf("invalid MQTT command JSON: %w", err))
		return
	}
	err := service.applyCommand(command)
	service.store.RecordRequest(mqttDeviceID, "write", bytesIn, 0, err)
}

func (service *mqttDeviceService) applyCommand(command map[string]any) error {
	device, ok := service.store.DeviceSnapshot(mqttDeviceID)
	if !ok {
		return errors.New("MQTT device model missing")
	}
	pointIDs := mqttCommandPointIDs(device.Points)
	resolve := func(name string) string {
		if pointID, exists := pointIDs[name]; exists {
			return pointID
		}
		return name
	}
	if pointName, ok := command["point"].(string); ok {
		value, exists := command["value"]
		if !exists {
			return errors.New("MQTT command missing value")
		}
		_, err := service.store.SetPoint(mqttDeviceID, resolve(pointName), value, "mqtt", true)
		return err
	}
	values := command
	if nested, ok := command["values"].(map[string]any); ok {
		values = nested
	}
	applied := 0
	var commandErrors []string
	for pointName, value := range values {
		if pointName == "values" {
			continue
		}
		if _, err := service.store.SetPoint(mqttDeviceID, resolve(pointName), value, "mqtt", true); err != nil {
			commandErrors = append(commandErrors, pointName+": "+err.Error())
			continue
		}
		applied++
	}
	if applied == 0 {
		if len(commandErrors) > 0 {
			return errors.New(strings.Join(commandErrors, "; "))
		}
		return errors.New("MQTT command contains no writable points")
	}
	if len(commandErrors) > 0 {
		return errors.New(strings.Join(commandErrors, "; "))
	}
	return nil
}

func writeMQTTConnect(writer io.Writer, clientID, username, password string) error {
	flags := byte(0x02)
	if username != "" {
		flags |= 0x80
	}
	if password != "" {
		flags |= 0x40
	}
	var body []byte
	body = appendMQTTString(body, "MQTT")
	body = append(body, 0x04, flags, 0x00, 0x1E)
	body = appendMQTTString(body, clientID)
	if username != "" {
		body = appendMQTTString(body, username)
	}
	if password != "" {
		body = appendMQTTString(body, password)
	}
	return writeMQTTPacket(writer, 0x10, body)
}

func writeMQTTSubscribe(writer io.Writer, packetID uint16, topic string) error {
	body := []byte{byte(packetID >> 8), byte(packetID)}
	body = appendMQTTString(body, topic)
	body = append(body, 0x00)
	return writeMQTTPacket(writer, 0x82, body)
}

func writeMQTTPublish(writer io.Writer, topic string, payload []byte) error {
	body := appendMQTTString(nil, topic)
	body = append(body, payload...)
	return writeMQTTPacket(writer, 0x30, body)
}

func appendMQTTString(destination []byte, value string) []byte {
	destination = append(destination, byte(len(value)>>8), byte(len(value)))
	return append(destination, value...)
}

func writeMQTTPacket(writer io.Writer, header byte, body []byte) error {
	packet := []byte{header}
	packet = append(packet, encodeMQTTRemainingLength(len(body))...)
	packet = append(packet, body...)
	_, err := writer.Write(packet)
	return err
}

func encodeMQTTRemainingLength(length int) []byte {
	var encoded []byte
	for {
		digit := byte(length % 128)
		length /= 128
		if length > 0 {
			digit |= 0x80
		}
		encoded = append(encoded, digit)
		if length == 0 {
			return encoded
		}
	}
}

func readMQTTPacket(reader io.Reader) (byte, []byte, int, error) {
	var first [1]byte
	if _, err := io.ReadFull(reader, first[:]); err != nil {
		return 0, nil, 0, err
	}
	remaining := 0
	multiplier := 1
	headerBytes := 1
	for index := 0; index < 4; index++ {
		var digit [1]byte
		if _, err := io.ReadFull(reader, digit[:]); err != nil {
			return 0, nil, headerBytes, err
		}
		headerBytes++
		remaining += int(digit[0]&127) * multiplier
		if digit[0]&128 == 0 {
			if remaining > 1024*1024 {
				return 0, nil, headerBytes, errors.New("MQTT packet too large")
			}
			body := make([]byte, remaining)
			if _, err := io.ReadFull(reader, body); err != nil {
				return 0, nil, headerBytes, err
			}
			return first[0], body, headerBytes + remaining, nil
		}
		multiplier *= 128
	}
	return 0, nil, headerBytes, errors.New("invalid MQTT remaining length")
}

func (service *mqttDeviceService) setConn(conn net.Conn) {
	service.connMu.Lock()
	service.conn = conn
	service.connMu.Unlock()
}

func (service *mqttDeviceService) clearConn(conn net.Conn) {
	service.connMu.Lock()
	if service.conn == conn {
		service.conn = nil
	}
	service.connMu.Unlock()
}

func (service *mqttDeviceService) Close() error {
	service.closeOnce.Do(func() {
		service.cancel()
		service.connMu.Lock()
		if service.conn != nil {
			_ = service.conn.Close()
		}
		service.connMu.Unlock()
		service.wg.Wait()
	})
	return nil
}

func waitContext(ctx context.Context, duration time.Duration) bool {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Point struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Category     string            `json:"category,omitempty"`
	DatabaseType string            `json:"database_type,omitempty"`
	Type         string            `json:"type"`
	Unit         string            `json:"unit,omitempty"`
	Value        any               `json:"value"`
	Writable     bool              `json:"writable"`
	Auto         bool              `json:"auto"`
	Quality      string            `json:"quality"`
	Address      map[string]string `json:"address"`
	Min          *float64          `json:"min,omitempty"`
	Max          *float64          `json:"max,omitempty"`
	Remark       string            `json:"remark,omitempty"`
	Logic        string            `json:"logic,omitempty"`
	DependsOn    []string          `json:"depends_on,omitempty"`
	Custom       bool              `json:"custom"`
	UpdatedAt    time.Time         `json:"updated_at"`
	wave         pointWave
}

type pointWave struct {
	Base   float64
	Amp    float64
	Period float64
	Phase  float64
	Step   float64
}

var errPointPersistence = errors.New("persist points")

type Device struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Protocol    string            `json:"protocol"`
	Description string            `json:"description"`
	Endpoint    string            `json:"endpoint"`
	Endpoints   map[string]string `json:"endpoints,omitempty"`
	Enabled     bool              `json:"enabled"`
	Mode        string            `json:"mode"`
	Fault       string            `json:"fault"`
	Points      []*Point          `json:"points"`
	Stats       ProtocolStats     `json:"stats"`
}

type ProtocolStats struct {
	ConnectionsTotal  uint64    `json:"connections_total"`
	ConnectionsActive int       `json:"connections_active"`
	Requests          uint64    `json:"requests"`
	Reads             uint64    `json:"reads"`
	Writes            uint64    `json:"writes"`
	Messages          uint64    `json:"messages"`
	BytesIn           uint64    `json:"bytes_in"`
	BytesOut          uint64    `json:"bytes_out"`
	Errors            uint64    `json:"errors"`
	LastActivity      time.Time `json:"last_activity,omitempty"`
	LastError         string    `json:"last_error,omitempty"`
}

type Event struct {
	Sequence uint64    `json:"sequence"`
	Time     time.Time `json:"time"`
	Level    string    `json:"level"`
	Type     string    `json:"type"`
	DeviceID string    `json:"device_id,omitempty"`
	PointID  string    `json:"point_id,omitempty"`
	Source   string    `json:"source,omitempty"`
	Message  string    `json:"message"`
}

type StoreSnapshot struct {
	GeneratedAt time.Time `json:"generated_at"`
	Scenario    string    `json:"scenario"`
	Devices     []*Device `json:"devices"`
	Events      []Event   `json:"events"`
}

type Store struct {
	mu               sync.RWMutex
	devices          []*Device
	byID             map[string]*Device
	defaultDeviceIDs map[string]struct{}
	points           map[string]map[string]*Point
	events           []Event
	eventSeq         uint64
	scenario         string
	startedAt        time.Time
	lastTick         time.Time
	pointsFile       string
	databaseFile     string
	db               *sql.DB
}

func f64(value float64) *float64 { return &value }

func newStore(cfg Config) *Store {
	now := time.Now()
	devices := []*Device{newHeatingStation(cfg, now)}
	devices = append(devices, newVirtualDevices(cfg, now)...)
	store := &Store{
		devices:          devices,
		byID:             make(map[string]*Device),
		defaultDeviceIDs: make(map[string]struct{}, len(devices)),
		points:           make(map[string]map[string]*Point),
		events:           make([]Event, 0, 100),
		scenario:         "normal",
		startedAt:        now,
		lastTick:         now,
		pointsFile:       strings.TrimSpace(cfg.PointsFile),
		databaseFile:     strings.TrimSpace(cfg.DatabaseFile),
	}
	for _, device := range devices {
		store.byID[device.ID] = device
		store.defaultDeviceIDs[device.ID] = struct{}{}
		store.points[device.ID] = make(map[string]*Point, len(device.Points))
		for _, point := range device.Points {
			point.UpdatedAt = now
			store.points[device.ID][point.ID] = point
		}
	}
	store.recordEventLocked("info", "system", "", "", "startup", "10 台设备模型已初始化（1 台多协议主设备 + 9 台 Web 虚拟设备）")
	return store
}

func newVirtualDevices(cfg Config, now time.Time) []*Device {
	names := []string{
		"二号换热站", "三号换热站", "四号循环泵站", "五号补水泵房", "六号能源站",
		"七号热源厂", "八号楼宇机房", "九号水力站", "十号计量站",
	}
	profiles := []string{"modbus", "s7", "opcua", "mqtt", "http", "modbus", "s7", "opcua", "mqtt"}
	devices := make([]*Device, 0, len(names))
	webPort := portOf(cfg.Web.Listen)

	for index, name := range names {
		number := index + 2
		deviceID := fmt.Sprintf("virtual-station-%02d", number)
		profile := profiles[index]
		endpoint := fmt.Sprintf("http://%s:%s/api/v1/devices/%s", cfg.PublicHost, webPort, deviceID)
		address := func(pointID string) map[string]string {
			return map[string]string{"database": pointID}
		}
		linkedFloat := func(id, pointName, category, unit string, value, minimum, maximum float64, writable bool, remark, logic string, depends ...string) *Point {
			point := newFloatPoint(id, pointName, unit, value, writable, !writable, pointWave{}, address(id), minimum, maximum)
			point.Category = category
			point.DatabaseType = "numeric"
			point.Remark = remark
			point.Logic = logic
			point.DependsOn = append([]string(nil), depends...)
			return point
		}

		base := float64(index)
		temperatureSetpoint := 58 + float64(index%3)
		valveSetpoint := 62 + float64(index%4)*3
		pumpSetpoint := 38 + float64(index%3)
		valveFraction := valveSetpoint / 100
		frequencyRatio := pumpSetpoint / 50
		flow := (110 + base*4) * frequencyRatio * math.Pow(valveFraction, 0.62)
		supplyTemperature := temperatureSetpoint - 0.8
		deltaTemperature := 11 + float64(index%3)
		returnTemperature := supplyTemperature - deltaTemperature
		returnPressure := 0.32 + base*0.004 + flow*0.00028
		deltaPressure := 0.38 * math.Pow(frequencyRatio, 2) * (1 - 0.30*valveFraction)
		supplyPressure := returnPressure + deltaPressure
		heat := waterHeatCoefficient * flow * deltaTemperature
		power := 18 * math.Pow(frequencyRatio, 3)

		device := &Device{
			ID:       deviceID,
			Name:     name,
			Protocol: profile + " · virtual",
			Description: "阀泵热工联动虚拟设备：写入阀位、泵启停、泵频或供温设定后，" +
				"实际阀位与频率按惯性跟随，并连续影响流量、压差、供回温、热量和功率。",
			Endpoint: endpoint,
			Endpoints: map[string]string{
				"http":    endpoint,
				"profile": strings.ToUpper(profile) + " virtual mapping",
			},
			Enabled: true,
			Mode:    "auto",
			Fault:   "none",
		}

		pumpRunning := newBoolPoint("pump_running", "循环泵运行命令", true, true, false, address("pump_running"))
		pumpRunning.Category = "控制"
		pumpRunning.DatabaseType = "boolean"
		pumpRunning.Remark = "关闭后频率、流量、压差与功率按设备惯性衰减"
		pumpRunning.Logic = "true：泵频跟随设定；false：泵频降至0Hz"

		device.Points = []*Point{
			{
				ID: "aligntime", Name: "采集时间", Category: "基础信息", DatabaseType: "timestamptz",
				Type: "string", Value: now.Format(time.RFC3339Nano), Auto: true, Quality: "good",
				Address: address("aligntime"), Remark: "每个模拟 tick 更新",
			},
			linkedFloat("temperature_setpoint", "供温设定值", "控制", "℃", temperatureSetpoint, 20, 90, true,
				"换热后的目标供水温度", "供温闭环目标"),
			linkedFloat("valve_setpoint", "调节阀设定开度", "控制", "%", valveSetpoint, 0, 100, true,
				"阀门命令；改变水力阻力和换热能力", "实际阀位按一阶惯性跟随"),
			linkedFloat("valve_opening", "调节阀实际开度", "阀门", "%", valveSetpoint, 0, 100, false,
				"执行器反馈", "一阶惯性跟随 valve_setpoint", "valve_setpoint"),
			pumpRunning,
			linkedFloat("pump_frequency_setpoint", "循环泵频率设定", "控制", "Hz", pumpSetpoint, 0, 50, true,
				"泵运行时的目标频率", "泵运行命令有效时下发", "pump_running"),
			linkedFloat("pump_frequency", "循环泵实际频率", "循环泵", "Hz", pumpSetpoint, 0, 50, false,
				"变频器反馈", "一阶惯性跟随频率设定", "pump_running", "pump_frequency_setpoint"),
			linkedFloat("pump_power", "循环泵实际功率", "循环泵", "kW", power, 0, 1000, false,
				"符合离心泵相似定律", "18×(pump_frequency/50)^3", "pump_frequency"),
			linkedFloat("supply_temperature", "供水温度", "温度", "℃", supplyTemperature, -50, 150, false,
				"受设定温度、阀位、流量和换热惯性共同影响", "换热器动态输出", "temperature_setpoint", "valve_opening", "instant_flow"),
			linkedFloat("return_temperature", "回水温度", "温度", "℃", returnTemperature, -50, 150, false,
				"负荷取热后的回水温度", "supply_temperature-instant_heat/(0.0041868×instant_flow)", "supply_temperature", "instant_heat", "instant_flow"),
			linkedFloat("temperature_delta", "供回水温差", "温度", "℃", deltaTemperature, 0, 100, false,
				"供回水实时温差", "supply_temperature-return_temperature", "supply_temperature", "return_temperature"),
			linkedFloat("supply_pressure", "供水压力", "压力", "MPa", supplyPressure, 0, 5, false,
				"回压叠加泵扬程", "return_pressure+differential_pressure/1000", "return_pressure", "differential_pressure"),
			linkedFloat("return_pressure", "回水压力", "压力", "MPa", returnPressure, 0, 5, false,
				"静压叠加流量沿程阻力", "0.32+站点修正+instant_flow×0.00028", "instant_flow"),
			linkedFloat("differential_pressure", "供回水压差", "压力", "kPa", deltaPressure*1000, 0, 5000, false,
				"阀门越关小，同频率下泵压差越高、流量越低", "泵频平方特性与阀门阻力曲线", "pump_frequency", "valve_opening"),
			linkedFloat("instant_flow", "瞬时流量", "流量", "t/h", flow, 0, 10000, false,
				"阀门开度和泵频共同决定", "设计流量×频率比×(阀位比^0.62)", "pump_frequency", "valve_opening"),
			linkedFloat("instant_heat", "瞬时热量", "热量", "GJ/h", heat, 0, 1e6, false,
				"实际供热量", "0.0041868×instant_flow×temperature_delta", "instant_flow", "temperature_delta"),
		}
		assignVirtualProtocolAddresses(device, profile)
		for _, point := range device.Points {
			point.UpdatedAt = now
		}
		devices = append(devices, device)
	}
	return devices
}

func assignVirtualProtocolAddresses(device *Device, profile string) {
	modbusOffsets := map[string]int{"IR": 0, "HR": 0, "DI": 0, "COIL": 0}
	s7RealOffset, s7BitOffset := 0, 0
	for _, point := range device.Points {
		httpAddress := "telemetry." + point.ID
		if point.Writable {
			httpAddress += " / control." + point.ID
		}
		point.Address["http"] = httpAddress
		if point.Type == "string" || profile == "http" {
			continue
		}

		switch profile {
		case "modbus":
			area, base := "IR", 30001
			if point.Type == "boolean" {
				area, base = "DI", 10001
				if point.Writable {
					area, base = "COIL", 1
				}
			} else if point.Writable {
				area, base = "HR", 40001
			}
			offset := modbusOffsets[area]
			modbusOffsets[area]++
			scale := ""
			if point.Type == "float" {
				scale = " ×0.1"
				if point.Unit == "MPa" {
					scale = " ×0.001"
				}
			}
			point.Address[profile] = fmt.Sprintf("%05d / %s%d%s", base+offset, area, offset, scale)
		case "s7":
			if point.Type == "boolean" {
				point.Address[profile] = fmt.Sprintf("DB1.DBX%d.%d / BOOL", 64+s7BitOffset/8, s7BitOffset%8)
				s7BitOffset++
			} else {
				point.Address[profile] = fmt.Sprintf("DB1.DBD%d / REAL", s7RealOffset)
				s7RealOffset += 4
			}
		case "opcua":
			point.Address[profile] = fmt.Sprintf("ns=2;s=%s.%s", device.ID, point.ID)
		case "mqtt":
			field := device.ID + "." + point.ID
			point.Address[profile] = "telemetry." + field
			if point.Writable {
				point.Address[profile] += " / command." + field
			}
		}
	}
}

func newFloatPoint(id, name, unit string, value float64, writable, auto bool, wave pointWave, address map[string]string, min, max float64) *Point {
	return &Point{ID: id, Name: name, Type: "float", Unit: unit, Value: value, Writable: writable, Auto: auto, Quality: "good", Address: address, Min: f64(min), Max: f64(max), wave: wave}
}

func newIntPoint(id, name, unit string, value int64, writable, auto bool, wave pointWave, address map[string]string, min, max float64) *Point {
	return &Point{ID: id, Name: name, Type: "integer", Unit: unit, Value: value, Writable: writable, Auto: auto, Quality: "good", Address: address, Min: f64(min), Max: f64(max), wave: wave}
}

func newBoolPoint(id, name string, value bool, writable, auto bool, address map[string]string) *Point {
	return &Point{ID: id, Name: name, Type: "boolean", Value: value, Writable: writable, Auto: auto, Quality: "good", Address: address}
}

func portOf(address string) string {
	index := strings.LastIndex(address, ":")
	if index < 0 {
		return ""
	}
	return address[index+1:]
}

func (store *Store) StartedAt() time.Time {
	return store.startedAt
}

func (store *Store) Snapshot(eventLimit int) StoreSnapshot {
	store.mu.RLock()
	defer store.mu.RUnlock()
	devices := make([]*Device, 0, len(store.devices))
	for _, source := range store.devices {
		devices = append(devices, cloneDevice(source))
	}
	if eventLimit < 0 {
		eventLimit = 0
	}
	if eventLimit > len(store.events) {
		eventLimit = len(store.events)
	}
	events := make([]Event, eventLimit)
	for index := 0; index < eventLimit; index++ {
		events[index] = store.events[len(store.events)-1-index]
	}
	return StoreSnapshot{GeneratedAt: time.Now(), Scenario: store.scenario, Devices: devices, Events: events}
}

func (store *Store) DeviceSnapshot(id string) (*Device, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	source, ok := store.byID[id]
	if !ok {
		return nil, false
	}
	return cloneDevice(source), true
}

func cloneDevice(source *Device) *Device {
	device := *source
	if source.Endpoints != nil {
		device.Endpoints = make(map[string]string, len(source.Endpoints))
		for key, value := range source.Endpoints {
			device.Endpoints[key] = value
		}
	}
	device.Points = make([]*Point, 0, len(source.Points))
	for _, sourcePoint := range source.Points {
		device.Points = append(device.Points, clonePoint(sourcePoint))
	}
	return &device
}

func clonePoint(source *Point) *Point {
	point := *source
	point.Address = make(map[string]string, len(source.Address))
	for key, value := range source.Address {
		point.Address[key] = value
	}
	point.DependsOn = append([]string(nil), source.DependsOn...)
	return &point
}

func (store *Store) PointValue(deviceID, pointID string) (any, bool) {
	store.mu.RLock()
	defer store.mu.RUnlock()
	point := store.points[deviceID][pointID]
	if point == nil {
		return nil, false
	}
	return point.Value, true
}

func validEntityID(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for index, char := range []byte(value) {
		letter := char >= 97 && char <= 122 || char >= 65 && char <= 90
		digit := char >= 48 && char <= 57
		if index == 0 {
			if !letter && char != 95 {
				return false
			}
			continue
		}
		if !letter && !digit && char != 45 && char != 95 && char != 46 {
			return false
		}
	}
	return true
}

func (store *Store) AddDevice(device *Device, source string) error {
	if device == nil {
		return errors.New("device is required")
	}
	if err := prepareDevice(device); err != nil {
		return err
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	if store.byID[device.ID] != nil {
		return errors.New("device already exists")
	}
	if err := store.persistDeviceInsertLocked(device); err != nil {
		return err
	}
	store.devices = append(store.devices, device)
	store.byID[device.ID] = device
	store.points[device.ID] = make(map[string]*Point)
	store.recordEventLocked("info", "device_create", device.ID, "", source, "创建自定义设备 "+device.Name)
	return nil
}

func prepareDevice(device *Device) error {
	device.ID = strings.TrimSpace(device.ID)
	device.Name = strings.TrimSpace(device.Name)
	device.Protocol = strings.TrimSpace(device.Protocol)
	device.Description = strings.TrimSpace(device.Description)
	device.Endpoint = strings.TrimSpace(device.Endpoint)
	if !validEntityID(device.ID) {
		return errors.New("device id must start with a letter or underscore and contain only letters, numbers, dash, underscore or dot")
	}
	if device.Name == "" || len([]rune(device.Name)) > 80 {
		return errors.New("device name is required and must not exceed 80 characters")
	}
	if device.Protocol == "" {
		device.Protocol = "virtual"
	}
	if len(device.Protocol) > 40 || len(device.Description) > 500 || len(device.Endpoint) > 300 {
		return errors.New("device metadata is too long")
	}
	if device.Mode == "" {
		device.Mode = "auto"
	}
	if device.Fault == "" {
		device.Fault = "none"
	}
	if device.Mode != "auto" && device.Mode != "manual" || !validFault(device.Fault) {
		return errors.New("invalid initial device state")
	}
	if device.Endpoints == nil {
		device.Endpoints = map[string]string{}
	}
	device.Points = []*Point{}
	return nil
}

func preparePointDefinition(point *Point) (any, error) {
	if point == nil {
		return nil, errors.New("point is required")
	}
	point.ID = strings.TrimSpace(point.ID)
	point.Name = strings.TrimSpace(point.Name)
	point.Category = strings.TrimSpace(point.Category)
	point.DatabaseType = strings.TrimSpace(point.DatabaseType)
	point.Type = strings.ToLower(strings.TrimSpace(point.Type))
	point.Unit = strings.TrimSpace(point.Unit)
	point.Remark = strings.TrimSpace(point.Remark)
	point.Logic = strings.TrimSpace(point.Logic)
	if !validEntityID(point.ID) {
		return nil, errors.New("point id must start with a letter or underscore and contain only letters, numbers, dash, underscore or dot")
	}
	if point.Name == "" || len([]rune(point.Name)) > 80 {
		return nil, errors.New("point name is required and must not exceed 80 characters")
	}
	if point.Value == nil {
		return nil, errors.New("point value is required")
	}
	if point.Type != "float" && point.Type != "integer" && point.Type != "boolean" && point.Type != "string" {
		return nil, errors.New("point type must be float, integer, boolean or string")
	}
	if point.Min != nil && point.Max != nil && *point.Min > *point.Max {
		return nil, errors.New("point min must not exceed max")
	}
	if point.Type == "boolean" || point.Type == "string" {
		if point.Min != nil || point.Max != nil {
			return nil, errors.New("min and max are only supported for numeric points")
		}
	}
	normalized, err := normalizeValue(point, point.Value)
	if err != nil {
		return nil, err
	}
	if point.Category == "" {
		point.Category = "自定义"
	}
	if point.DatabaseType == "" {
		point.DatabaseType = map[string]string{"float": "numeric", "integer": "integer", "boolean": "boolean", "string": "text"}[point.Type]
	}
	cleanAddress := make(map[string]string)
	for key, value := range point.Address {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key != "" && value != "" {
			cleanAddress[key] = value
		}
	}
	if cleanAddress["database"] == "" {
		cleanAddress["database"] = point.ID
	}
	if cleanAddress["http"] == "" {
		cleanAddress["http"] = "telemetry." + point.ID
	}
	const indirectAddress = "通过 OPC UA / HTTP / MQTT 暴露"
	if value := cleanAddress["modbus"]; value != "" && value != indirectAddress {
		area, _, factor, ok := parseModbusPointAddress(value)
		if !ok {
			return nil, errors.New("invalid modbus address; use IR16 ×0.1, HR16, COIL2 or DI2")
		}
		if area == "COIL" || area == "DI" {
			if point.Type != "boolean" && point.Type != "integer" {
				return nil, errors.New("modbus COIL and DI require a boolean or integer point")
			}
			if factor != 1 {
				return nil, errors.New("modbus COIL and DI do not support a scale factor")
			}
		} else if point.Type != "float" && point.Type != "integer" {
			return nil, errors.New("modbus IR and HR require a numeric point")
		}
	}
	if value := cleanAddress["s7"]; value != "" && value != indirectAddress {
		if _, ok := parseS7PointAddress(value); !ok {
			return nil, errors.New("invalid s7 address; use DB1.DBX<byte>.<bit> or DB1.DBD<byte>")
		}
	}
	point.Address = cleanAddress
	point.Value = normalized
	point.Quality = "good"
	point.UpdatedAt = time.Now()
	return normalized, nil
}

func initializePointWave(point *Point, index int) {
	point.wave = pointWave{}
	if !point.Auto || point.Type != "float" && point.Type != "integer" {
		return
	}
	base, _ := toFloat(point.Value)
	amplitude := math.Max(math.Abs(base)*0.03, 0.1)
	if point.Min != nil && point.Max != nil && *point.Max > *point.Min {
		amplitude = math.Min(amplitude, (*point.Max-*point.Min)*0.08)
	}
	point.wave = pointWave{Base: base, Amp: amplitude, Period: 55 + float64(index%6)*9, Phase: float64(index) * 0.31}
}

func (store *Store) AddPoint(deviceID string, point *Point, source string) (any, error) {
	if point != nil {
		point.Custom = true
	}
	normalized, err := preparePointDefinition(point)
	if err != nil {
		return nil, err
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return nil, errors.New("unknown device")
	}
	if store.points[deviceID][point.ID] != nil {
		return nil, errors.New("point already exists")
	}
	if err := validateUniqueProtocolAddresses(device.Points, point, ""); err != nil {
		return nil, err
	}
	initializePointWave(point, len(device.Points))
	if err := store.persistPointDefinitionLocked(deviceID, point); err != nil {
		return nil, err
	}
	device.Points = append(device.Points, point)
	store.points[deviceID][point.ID] = point
	store.recordEventLocked("info", "point_create", deviceID, point.ID, source, "创建自定义点位 "+point.Name)
	if store.db == nil {
		if err := store.persistHeatingStationPointsLocked(deviceID); err != nil {
			return normalized, err
		}
	}
	return normalized, nil
}

func (store *Store) UpdatePointDefinition(deviceID, pointID string, replacement *Point, source string) (*Point, error) {
	if replacement == nil {
		return nil, errors.New("point is required")
	}
	if replacement.ID == "" {
		replacement.ID = pointID
	}
	if replacement.ID != pointID {
		return nil, errors.New("point id must match request path")
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return nil, errors.New("unknown device")
	}
	current := store.points[deviceID][pointID]
	if current == nil {
		return nil, errors.New("unknown point")
	}
	replacement.Custom = current.Custom
	if _, err := preparePointDefinition(replacement); err != nil {
		return nil, err
	}
	if err := validateUniqueProtocolAddresses(device.Points, replacement, pointID); err != nil {
		return nil, err
	}
	replacement.Quality = current.Quality
	initializePointWave(replacement, pointIndex(device, pointID))
	if err := store.persistPointDefinitionLocked(deviceID, replacement); err != nil {
		return nil, err
	}
	for index, point := range device.Points {
		if point.ID == pointID {
			device.Points[index] = replacement
			break
		}
	}
	store.points[deviceID][pointID] = replacement
	store.recordEventLocked("info", "point_update", deviceID, pointID, source, "更新点位定义 "+replacement.Name)
	if store.db == nil {
		if err := store.persistHeatingStationPointsLocked(deviceID); err != nil {
			return nil, err
		}
	}
	return clonePoint(replacement), nil
}

func pointIndex(device *Device, pointID string) int {
	for index, point := range device.Points {
		if point.ID == pointID {
			return index
		}
	}
	return 0
}

func (store *Store) DeletePoint(deviceID, pointID, source string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return errors.New("unknown device")
	}
	point := store.points[deviceID][pointID]
	if point == nil {
		return errors.New("unknown point")
	}
	if !point.Custom {
		return errors.New("built-in point cannot be deleted")
	}
	if err := store.persistPointDeletionLocked(deviceID, pointID); err != nil {
		return err
	}
	index := pointIndex(device, pointID)
	device.Points = append(device.Points[:index], device.Points[index+1:]...)
	delete(store.points[deviceID], pointID)
	store.recordEventLocked("info", "point_delete", deviceID, pointID, source, "删除自定义点位 "+point.Name)
	if store.db != nil {
		return nil
	}
	return store.persistHeatingStationPointsLocked(deviceID)
}

func (store *Store) LoadPointDefinitions() error {
	points, byID, found, err := readPointDefinitionsFile(store.pointsFile)
	if err != nil || !found {
		return err
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[heatingStationDeviceID]
	if device == nil {
		return errors.New("heating station model missing")
	}
	device.Points = points
	store.points[heatingStationDeviceID] = byID
	store.recordEventLocked("info", "points_load", heatingStationDeviceID, "", "config", fmt.Sprintf("已加载 %d 个持久化点位", len(points)))
	return nil
}

func readPointDefinitionsFile(path string) ([]*Point, map[string]*Point, bool, error) {
	if path == "" {
		return nil, nil, false, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("read points file: %w", err)
	}
	var points []*Point
	if err := json.Unmarshal(data, &points); err != nil {
		return nil, nil, false, fmt.Errorf("parse points file: %w", err)
	}
	if len(points) == 0 {
		return nil, nil, false, errors.New("points file must contain at least one point")
	}
	byID := make(map[string]*Point, len(points))
	validated := make([]*Point, 0, len(points))
	for index, point := range points {
		if _, err := preparePointDefinition(point); err != nil {
			return nil, nil, false, fmt.Errorf("point %d: %w", index, err)
		}
		if byID[point.ID] != nil {
			return nil, nil, false, fmt.Errorf("duplicate point id %q", point.ID)
		}
		if err := validateUniqueProtocolAddresses(validated, point, ""); err != nil {
			return nil, nil, false, fmt.Errorf("point %d: %w", index, err)
		}
		initializePointWave(point, index)
		byID[point.ID] = point
		validated = append(validated, point)
	}
	return points, byID, true, nil
}

func validateUniqueProtocolAddresses(points []*Point, candidate *Point, skipID string) error {
	candidateAddresses := protocolAddressKeys(candidate)
	for _, point := range points {
		if point.ID == skipID {
			continue
		}
		otherAddresses := protocolAddressKeys(point)
		for kind, address := range candidateAddresses {
			if address != "" && address == otherAddresses[kind] {
				return fmt.Errorf("%s address %q is already used by point %s", kind, address, point.ID)
			}
		}
	}
	return nil
}

func protocolAddressKeys(point *Point) map[string]string {
	result := make(map[string]string, 9)
	if point == nil {
		return result
	}
	if area, offset, _, ok := parseModbusPointAddress(point.Address["modbus"]); ok {
		result["modbus"] = fmt.Sprintf("%s%d", area, offset)
	}
	if address, ok := parseS7PointAddress(point.Address["s7"]); ok {
		result["s7"] = fmt.Sprintf("%s:%d", address.kind, address.bitOffset)
	}
	result["opcua"] = opcuaPointAlias(point)
	mqttTelemetry, mqttCommand := parseMQTTPointAddress(point.Address["mqtt"], point.ID)
	result["mqtt telemetry"] = mqttTelemetry
	result["mqtt command"] = mqttCommand
	httpTelemetry, httpControl := parseHTTPPointAddress(point.Address["http"], point.ID)
	result["http telemetry"] = httpTelemetry
	result["http control"] = httpControl
	result["database"] = strings.TrimSpace(point.Address["database"])
	result["iec61850"] = strings.TrimSpace(point.Address["iec61850"])
	return result
}

func (store *Store) persistHeatingStationPointsLocked(deviceID string) error {
	if deviceID != heatingStationDeviceID || store.pointsFile == "" {
		return nil
	}
	data, err := json.MarshalIndent(store.byID[heatingStationDeviceID].Points, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: encode: %v", errPointPersistence, err)
	}
	data = append(data, '\n')
	if err := writeFileAtomic(store.pointsFile, data); err != nil {
		return fmt.Errorf("%w: %v", errPointPersistence, err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	temporaryPath := file.Name()
	keep := false
	defer func() {
		_ = file.Close()
		if !keep {
			_ = os.Remove(temporaryPath)
		}
	}()
	if _, err := file.Write(data); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return err
	}
	keep = true
	return nil
}

func (store *Store) SetPoint(deviceID, pointID string, value any, source string, requireWritable bool) (any, error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return nil, errors.New("unknown device")
	}
	point := store.points[deviceID][pointID]
	if point == nil {
		return nil, errors.New("unknown point")
	}
	if requireWritable && !point.Writable {
		return nil, errors.New("point is read-only")
	}
	normalized, err := normalizeValue(point, value)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	workingDevice := cloneDevice(device)
	workingPoints := pointMap(workingDevice.Points)
	workingPoint := workingPoints[pointID]
	workingPoint.Value = normalized
	workingPoint.UpdatedAt = now
	workingPoint.Quality = "good"
	applyStationCommandAliases(workingDevice, workingPoints, pointID, normalized, now)
	changed := make([]*Point, 0, 4)
	for _, candidate := range workingDevice.Points {
		current := store.points[deviceID][candidate.ID]
		if candidate.ID == pointID || current != nil && (!reflect.DeepEqual(candidate.Value, current.Value) || candidate.Quality != current.Quality) {
			changed = append(changed, candidate)
		}
	}
	if err := store.persistDeviceAndPointValuesLocked(workingDevice, changed); err != nil {
		return nil, err
	}
	device.Mode = workingDevice.Mode
	for _, changedPoint := range changed {
		current := store.points[deviceID][changedPoint.ID]
		current.Value = changedPoint.Value
		current.UpdatedAt = changedPoint.UpdatedAt
		current.Quality = changedPoint.Quality
	}
	device.Stats.Writes++
	device.Stats.Requests++
	device.Stats.LastActivity = now
	store.recordEventLocked("info", "point_write", deviceID, pointID, source, fmt.Sprintf("%s 写入 %v", point.Name, normalized))
	return normalized, nil
}

func normalizeValue(point *Point, value any) (any, error) {
	switch point.Type {
	case "float":
		number, err := toFloat(value)
		if err != nil {
			return nil, errors.New("value must be a number")
		}
		if point.Min != nil && number < *point.Min {
			return nil, fmt.Errorf("value below minimum %.3f", *point.Min)
		}
		if point.Max != nil && number > *point.Max {
			return nil, fmt.Errorf("value above maximum %.3f", *point.Max)
		}
		return math.Round(number*1000) / 1000, nil
	case "integer":
		number, err := toFloat(value)
		if err != nil || math.Trunc(number) != number {
			return nil, errors.New("value must be an integer")
		}
		if point.Min != nil && number < *point.Min {
			return nil, fmt.Errorf("value below minimum %.0f", *point.Min)
		}
		if point.Max != nil && number > *point.Max {
			return nil, fmt.Errorf("value above maximum %.0f", *point.Max)
		}
		return int64(number), nil
	case "boolean":
		switch typed := value.(type) {
		case bool:
			return typed, nil
		case string:
			parsed, err := strconv.ParseBool(typed)
			if err != nil {
				return nil, errors.New("value must be a boolean")
			}
			return parsed, nil
		default:
			return nil, errors.New("value must be a boolean")
		}
	case "string":
		return fmt.Sprint(value), nil
	default:
		return nil, errors.New("unsupported point type")
	}
}

func toFloat(value any) (float64, error) {
	switch typed := value.(type) {
	case float64:
		return typed, nil
	case float32:
		return float64(typed), nil
	case int:
		return float64(typed), nil
	case int32:
		return float64(typed), nil
	case int64:
		return float64(typed), nil
	case uint16:
		return float64(typed), nil
	case uint32:
		return float64(typed), nil
	case json.Number:
		return typed.Float64()
	case string:
		return strconv.ParseFloat(typed, 64)
	default:
		return 0, errors.New("not numeric")
	}
}

func (store *Store) SetDevice(deviceID string, enabled *bool, mode, fault, source string) error {
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return errors.New("unknown device")
	}
	if mode != "" && mode != "auto" && mode != "manual" {
		return errors.New("mode must be auto or manual")
	}
	if fault != "" && !validFault(fault) {
		return errors.New("fault must be none, offline, stale or noisy")
	}
	next := cloneDevice(device)
	nextPoints := pointMap(next.Points)
	changedPoints := make([]*Point, 0, heatingStationZones+1)
	if enabled != nil {
		next.Enabled = *enabled
	}
	if mode != "" {
		next.Mode = mode
		if next.ID == heatingStationDeviceID {
			now := time.Now()
			setStationInt(nextPoints, "m_plc_control_mode", boolInt(mode == "auto"), now)
			if point := nextPoints["m_plc_control_mode"]; point != nil {
				changedPoints = append(changedPoints, point)
			}
			for zone := 1; zone <= heatingStationZones; zone++ {
				pointID := fmt.Sprintf("m_plc_control_mode_%d", zone)
				setStationInt(nextPoints, pointID, boolInt(mode == "auto"), now)
				if point := nextPoints[pointID]; point != nil {
					changedPoints = append(changedPoints, point)
				}
			}
		}
	}
	if fault != "" {
		applyFaultLocked(next, fault)
	}
	if err := store.persistDeviceAndPointValuesLocked(next, changedPoints); err != nil {
		return err
	}
	if enabled != nil {
		device.Enabled = *enabled
	}
	if mode != "" {
		device.Mode = mode
		for _, point := range changedPoints {
			current := store.points[device.ID][point.ID]
			current.Value = point.Value
			current.UpdatedAt = point.UpdatedAt
			current.Quality = point.Quality
		}
	}
	if fault != "" {
		applyFaultLocked(device, fault)
	}
	store.recordEventLocked("info", "device_state", deviceID, "", source, fmt.Sprintf("enabled=%t mode=%s fault=%s", device.Enabled, device.Mode, device.Fault))
	return nil
}

func validFault(fault string) bool {
	switch fault {
	case "none", "offline", "stale", "noisy":
		return true
	default:
		return false
	}
}

func applyFaultLocked(device *Device, fault string) {
	device.Fault = fault
	for _, point := range device.Points {
		switch fault {
		case "offline":
			point.Quality = "bad"
		case "stale":
			point.Quality = "uncertain"
		default:
			point.Quality = "good"
		}
	}
}

func (store *Store) ApplyScenario(name, source string) error {
	switch name {
	case "normal", "high-load", "network-fault", "stale-data":
	default:
		return errors.New("unknown scenario")
	}

	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[heatingStationDeviceID]
	if device == nil {
		return errors.New("heating station model missing")
	}
	now := time.Now()
	for index, candidate := range store.devices {
		candidate.Enabled = true
		candidate.Mode = "auto"
		applyFaultLocked(candidate, "none")
		if strings.HasPrefix(candidate.ID, "virtual-station-") {
			virtualPoints := store.points[candidate.ID]
			virtualIndex := index - 1
			setStationValue(virtualPoints, "pump_running", true, now)
			setStationFloat(virtualPoints, "temperature_setpoint", 58+float64(virtualIndex%3), now)
			setStationFloat(virtualPoints, "valve_setpoint", 62+float64(virtualIndex%4)*3, now)
			setStationFloat(virtualPoints, "pump_frequency_setpoint", 38+float64(virtualIndex%3), now)
		}
	}
	points := store.points[heatingStationDeviceID]
	setStationInt(points, "m_plc_control_mode", 1, now)
	setStationInt(points, "m_valve_controltype", 1, now)
	setStationFloat(points, "m_001opening_p", 8, now)
	for zone := 1; zone <= heatingStationZones; zone++ {
		z := strconv.Itoa(zone)
		setStationInt(points, "m_plc_control_mode_"+z, 1, now)
		setStationInt(points, "m_valve_controltype_"+z, 1, now)
		setStationFloat(points, "m_026t_"+z, 58+float64(zone-1)*2, now)
		setStationFloat(points, "m_004sett_"+z, 58+float64(zone-1)*2, now)
		setStationFloat(points, "m_027p_"+z, 115+float64(zone-1)*10, now)
		for valve := 1; valve <= 2; valve++ {
			setStationInt(points, fmt.Sprintf("m_valve_controllable_%d_%d", zone, valve), 1, now)
		}
	}

	switch name {
	case "high-load":
		for _, candidate := range store.devices {
			applyFaultLocked(candidate, "noisy")
		}
		for zone := 1; zone <= heatingStationZones; zone++ {
			z := strconv.Itoa(zone)
			setStationFloat(points, "m_026t_"+z, 64+float64(zone-1)*2, now)
			setStationFloat(points, "m_004sett_"+z, 64+float64(zone-1)*2, now)
			setStationFloat(points, "m_027p_"+z, 155+float64(zone-1)*10, now)
		}
	case "network-fault":
		for _, candidate := range store.devices {
			applyFaultLocked(candidate, "offline")
		}
	case "stale-data":
		for _, candidate := range store.devices {
			applyFaultLocked(candidate, "stale")
		}
	}
	store.scenario = name
	store.recordEventLocked("warn", "scenario", "", "", source, "全部设备场景切换为 "+name)
	return nil
}

func setPointLocked(point *Point, value any) {
	if point == nil {
		return
	}
	point.Value = value
	point.UpdatedAt = time.Now()
}

func (store *Store) updateVirtualDevicesLocked(now time.Time, elapsed time.Duration) {
	dt := elapsed.Seconds()
	if dt <= 0 || dt > 5 {
		dt = 0.5
	}
	seconds := float64(now.UnixNano()) / float64(time.Second)
	for index, device := range store.devices {
		if device.ID == heatingStationDeviceID || !device.Enabled || device.Fault == "offline" || device.Fault == "stale" {
			continue
		}
		points := store.points[device.ID]
		if strings.HasPrefix(device.ID, "virtual-station-") && points["valve_setpoint"] != nil {
			store.updateBuiltInVirtualStationLocked(device, points, index-1, now, dt, seconds)
			continue
		}
		for _, point := range device.Points {
			if point.ID == "aligntime" && point.Type == "string" {
				point.Value = now.Format(time.RFC3339Nano)
				point.UpdatedAt = now
				point.Quality = "good"
				continue
			}
			updateWavePointLocked(device, point, now, seconds)
		}
	}
}

func updateWavePointLocked(device *Device, point *Point, now time.Time, seconds float64) {
	if !device.Enabled || device.Mode != "auto" || device.Fault == "offline" || device.Fault == "stale" || !point.Auto || point.wave.Period <= 0 || point.Type != "float" && point.Type != "integer" {
		return
	}
	angle := seconds/point.wave.Period*2*math.Pi + point.wave.Phase
	value := point.wave.Base + point.wave.Amp*math.Sin(angle)
	if device.Fault == "noisy" {
		value += point.wave.Amp * 0.35 * math.Sin(angle*5.7+point.wave.Phase)
	}
	if point.Min != nil && value < *point.Min {
		value = *point.Min
	}
	if point.Max != nil && value > *point.Max {
		value = *point.Max
	}
	if point.Type == "integer" {
		point.Value = int64(math.Round(value))
	} else {
		point.Value = math.Round(value*1000) / 1000
	}
	point.UpdatedAt = now
	point.Quality = "good"
}

func (store *Store) updateBuiltInVirtualStationLocked(device *Device, points map[string]*Point, stationIndex int, now time.Time, dt, seconds float64) {
	setStationValue(points, "aligntime", now.Format(time.RFC3339Nano), now)
	base := float64(stationIndex)
	pumpRunning, _ := points["pump_running"].Value.(bool)
	targetFrequency := 0.0
	if pumpRunning {
		targetFrequency = stationNumber(points, "pump_frequency_setpoint")
	}
	actualFrequency := approach(stationNumber(points, "pump_frequency"), targetFrequency, 5, dt)
	if actualFrequency < 0.05 {
		actualFrequency = 0
	}
	valveSetpoint := stationNumber(points, "valve_setpoint")
	actualValve := approach(stationNumber(points, "valve_opening"), valveSetpoint, 6, dt)
	valveFraction := clamp(actualValve/100, 0, 1)
	frequencyRatio := clamp(actualFrequency/50, 0, 1)

	designFlow := 110 + base*4
	targetFlow := 0.0
	if actualFrequency > 1 && actualValve > 0.2 {
		targetFlow = designFlow * frequencyRatio * math.Pow(valveFraction, 0.62)
	}
	flow := approach(stationNumber(points, "instant_flow"), targetFlow, 4, dt)
	if flow < 0.01 {
		flow = 0
	}

	deltaPressureMPa := 0.0
	if actualFrequency > 1 {
		deltaPressureMPa = 0.38 * math.Pow(frequencyRatio, 2) * (1 - 0.30*valveFraction)
	}
	returnPressureTarget := 0.30 + base*0.004 + flow*0.00028
	returnPressure := approach(stationNumber(points, "return_pressure"), returnPressureTarget, 5, dt)
	deltaPressure := approach(stationNumber(points, "differential_pressure"), deltaPressureMPa*1000, 3, dt)
	supplyPressure := returnPressure + deltaPressure/1000

	load := 0.72 + 0.14*math.Sin(seconds/83+base*0.29) + 0.035*math.Sin(seconds/23+base)
	if store.scenario == "high-load" {
		load = 1.18 + 0.05*math.Sin(seconds/17+base)
	}
	load = clamp(load, 0.35, 1.30)
	supply := stationNumber(points, "supply_temperature")
	returnTemperature := stationNumber(points, "return_temperature")
	setpoint := stationNumber(points, "temperature_setpoint")
	if flow > 0.2 && pumpRunning {
		transferFactor := 0.12 + 0.88*math.Sqrt(valveFraction)
		targetSupply := returnTemperature + (setpoint-returnTemperature)*transferFactor
		supply = approach(supply, targetSupply, 12, dt)
		designHeat := (3.4 + base*0.16) * load * (0.12 + 0.88*valveFraction)
		availableHeat := waterHeatCoefficient * flow * 25
		targetHeat := math.Min(designHeat, availableHeat)
		targetDelta := targetHeat / (waterHeatCoefficient * math.Max(flow, 0.2))
		targetReturn := math.Max(22, supply-targetDelta)
		returnTemperature = approach(returnTemperature, targetReturn, 18, dt)
	} else {
		equalized := (supply + returnTemperature) / 2
		supply = approach(supply, equalized, 45, dt)
		returnTemperature = approach(returnTemperature, equalized, 45, dt)
	}

	noise := 0.0
	if device.Fault == "noisy" {
		noise = 0.012 * math.Sin(seconds*2.31+base)
	}
	measuredFlow := math.Max(0, flow*(1+noise))
	measuredSupply := supply + noise*1.4
	measuredReturn := returnTemperature + noise
	measuredDelta := math.Max(0, measuredSupply-measuredReturn)
	heat := waterHeatCoefficient * measuredFlow * measuredDelta
	power := 0.0
	if actualFrequency > 5 {
		power = 18 * math.Pow(frequencyRatio, 3)
	}

	setStationFloat(points, "valve_opening", actualValve, now)
	setStationFloat(points, "pump_frequency", actualFrequency, now)
	setStationFloat(points, "pump_power", power, now)
	setStationFloat(points, "instant_flow", measuredFlow, now)
	setStationFloat(points, "differential_pressure", math.Max(0, deltaPressure*(1+noise)), now)
	setStationFloat(points, "return_pressure", returnPressure, now)
	setStationFloat(points, "supply_pressure", supplyPressure, now)
	setStationFloat(points, "supply_temperature", measuredSupply, now)
	setStationFloat(points, "return_temperature", measuredReturn, now)
	setStationFloat(points, "temperature_delta", measuredDelta, now)
	setStationFloat(points, "instant_heat", heat, now)
}
func (store *Store) Tick(now time.Time) {
	store.mu.Lock()
	defer store.mu.Unlock()
	elapsed := now.Sub(store.lastTick)
	store.lastTick = now
	store.updateHeatingStationLocked(now, elapsed)
	if device := store.byID[heatingStationDeviceID]; device != nil {
		seconds := float64(now.UnixNano()) / float64(time.Second)
		for _, point := range device.Points {
			if point.Custom {
				updateWavePointLocked(device, point, now, seconds)
			}
		}
	}
	store.updateVirtualDevicesLocked(now, elapsed)
}

func (store *Store) IsAvailable(deviceID string) bool {
	store.mu.RLock()
	defer store.mu.RUnlock()
	device := store.byID[deviceID]
	return device != nil && device.Enabled && device.Fault != "offline"
}

func (store *Store) RecordConnection(deviceID string, delta int) {
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return
	}
	if delta > 0 {
		device.Stats.ConnectionsTotal++
	}
	device.Stats.ConnectionsActive += delta
	if device.Stats.ConnectionsActive < 0 {
		device.Stats.ConnectionsActive = 0
	}
	device.Stats.LastActivity = time.Now()
}

func (store *Store) RecordRequest(deviceID, operation string, bytesIn, bytesOut int, requestErr error) {
	store.mu.Lock()
	defer store.mu.Unlock()
	device := store.byID[deviceID]
	if device == nil {
		return
	}
	device.Stats.Requests++
	switch operation {
	case "read":
		device.Stats.Reads++
	case "write":
		device.Stats.Writes++
	case "message":
		device.Stats.Messages++
	}
	if bytesIn > 0 {
		device.Stats.BytesIn += uint64(bytesIn)
	}
	if bytesOut > 0 {
		device.Stats.BytesOut += uint64(bytesOut)
	}
	device.Stats.LastActivity = time.Now()
	if requestErr != nil {
		device.Stats.Errors++
		device.Stats.LastError = requestErr.Error()
		store.recordEventLocked("error", "protocol_error", deviceID, "", operation, requestErr.Error())
	}
}

func (store *Store) AddEvent(level, eventType, deviceID, pointID, source, message string) {
	store.mu.Lock()
	defer store.mu.Unlock()
	store.recordEventLocked(level, eventType, deviceID, pointID, source, message)
}

func (store *Store) recordEventLocked(level, eventType, deviceID, pointID, source, message string) {
	store.eventSeq++
	event := Event{Sequence: store.eventSeq, Time: time.Now(), Level: level, Type: eventType, DeviceID: deviceID, PointID: pointID, Source: source, Message: message}
	if len(store.events) >= 100 {
		copy(store.events, store.events[len(store.events)-99:])
		store.events = store.events[:99]
	}
	store.events = append(store.events, event)
}

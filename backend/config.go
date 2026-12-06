package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const appVersion = "0.5.0"

type Config struct {
	Name         string         `json:"name"`
	PublicHost   string         `json:"public_host"`
	TickInterval string         `json:"tick_interval"`
	PointsFile   string         `json:"points_file,omitempty"`
	DatabaseFile string         `json:"database_file,omitempty"`
	Web          WebConfig      `json:"web"`
	Modbus       ModbusConfig   `json:"modbus"`
	S7           S7Config       `json:"s7"`
	OPCUA        OPCUAConfig    `json:"opcua"`
	IEC61850     IEC61850Config `json:"iec61850"`
	MQTT         MQTTConfig     `json:"mqtt"`
}

type WebConfig struct {
	Listen           string `json:"listen"`
	UsernameEnv      string `json:"username_env"`
	PasswordEnv      string `json:"password_env"`
	SessionSecretEnv string `json:"session_secret_env"`
}

type ModbusConfig struct {
	Listen string `json:"listen"`
	UnitID byte   `json:"unit_id"`
}

type S7Config struct {
	Listen string `json:"listen"`
	Rack   int    `json:"rack"`
	Slot   int    `json:"slot"`
}

type OPCUAConfig struct {
	ListenHost   string `json:"listen_host"`
	EndpointHost string `json:"endpoint_host"`
	Port         int    `json:"port"`
}

type IEC61850Config struct {
	ListenHost    string `json:"listen_host"`
	Port          int    `json:"port"`
	IEDName       string `json:"ied_name"`
	LogicalDevice string `json:"logical_device"`
}

type MQTTConfig struct {
	Broker       string `json:"broker"`
	ClientID     string `json:"client_id"`
	PublishTopic string `json:"publish_topic"`
	CommandTopic string `json:"command_topic"`
	UsernameEnv  string `json:"username_env"`
	PasswordEnv  string `json:"password_env"`
}

func defaultConfig() Config {
	return Config{
		Name:         "iot-device-simulator",
		PublicHost:   "127.0.0.1",
		TickInterval: "1s",
		Web: WebConfig{
			Listen:           "127.0.0.1:18082",
			UsernameEnv:      "IOT_SIM_WEB_USERNAME",
			PasswordEnv:      "IOT_SIM_WEB_PASSWORD",
			SessionSecretEnv: "IOT_SIM_WEB_SESSION_SECRET",
		},
		Modbus: ModbusConfig{Listen: "127.0.0.1:1502", UnitID: 1},
		S7:     S7Config{Listen: "127.0.0.1:1102", Rack: 0, Slot: 1},
		OPCUA: OPCUAConfig{
			ListenHost:   "127.0.0.1",
			EndpointHost: "127.0.0.1",
			Port:         4840,
		},
		IEC61850: IEC61850Config{
			ListenHost:    "127.0.0.1",
			Port:          8102,
			IEDName:       "HeatStationIED",
			LogicalDevice: "LD0",
		},
		MQTT: MQTTConfig{
			Broker:       "tcp://127.0.0.1:1883",
			ClientID:     "iot-simulator-mqtt-device",
			PublishTopic: "simulator/heating-station/telemetry",
			CommandTopic: "simulator/heating-station/command",
			UsernameEnv:  "IOT_SIM_MQTT_USERNAME",
			PasswordEnv:  "IOT_SIM_MQTT_PASSWORD",
		},
	}
}

func loadConfig(path string) (Config, error) {
	cfg := defaultConfig()
	if strings.TrimSpace(path) == "" {
		if err := cfg.validate(); err != nil {
			return Config{}, err
		}
		return cfg, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("打开配置文件: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("解析配置文件: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return Config{}, errors.New("配置文件只能包含一个 JSON 对象")
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (cfg Config) tickDuration() time.Duration {
	value, _ := time.ParseDuration(cfg.TickInterval)
	return value
}

func (cfg Config) validate() error {
	if strings.TrimSpace(cfg.Name) == "" {
		return errors.New("name 不能为空")
	}
	if strings.TrimSpace(cfg.PublicHost) == "" {
		return errors.New("public_host 不能为空")
	}
	interval, err := time.ParseDuration(cfg.TickInterval)
	if err != nil || interval < 200*time.Millisecond || interval > time.Minute {
		return errors.New("tick_interval 必须在 200ms 到 1m 之间")
	}
	for key, envName := range map[string]string{
		"web.username_env":       cfg.Web.UsernameEnv,
		"web.password_env":       cfg.Web.PasswordEnv,
		"web.session_secret_env": cfg.Web.SessionSecretEnv,
	} {
		if strings.TrimSpace(envName) == "" {
			return fmt.Errorf("%s 不能为空", key)
		}
	}
	for key, address := range map[string]string{
		"web.listen":    cfg.Web.Listen,
		"modbus.listen": cfg.Modbus.Listen,
		"s7.listen":     cfg.S7.Listen,
	} {
		if err := validateListenAddress(address); err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
	}
	if cfg.Modbus.UnitID == 0 || cfg.Modbus.UnitID > 247 {
		return errors.New("modbus.unit_id 必须在 1 到 247 之间")
	}
	if cfg.S7.Rack < 0 || cfg.S7.Rack > 7 || cfg.S7.Slot < 0 || cfg.S7.Slot > 31 {
		return errors.New("s7.rack 或 s7.slot 超出范围")
	}
	if net.ParseIP(cfg.OPCUA.ListenHost) == nil && cfg.OPCUA.ListenHost != "localhost" {
		return errors.New("opcua.listen_host 必须是 IP 地址或 localhost")
	}
	if strings.TrimSpace(cfg.OPCUA.EndpointHost) == "" {
		return errors.New("opcua.endpoint_host 不能为空")
	}
	if cfg.OPCUA.Port < 1 || cfg.OPCUA.Port > 65535 {
		return errors.New("opcua.port 超出范围")
	}
	if net.ParseIP(cfg.IEC61850.ListenHost) == nil && cfg.IEC61850.ListenHost != "localhost" {
		return errors.New("iec61850.listen_host 必须是 IP 地址或 localhost")
	}
	if cfg.IEC61850.Port < 1 || cfg.IEC61850.Port > 65535 {
		return errors.New("iec61850.port 超出范围")
	}
	if !validIEC61850Name(cfg.IEC61850.IEDName) || !validIEC61850Name(cfg.IEC61850.LogicalDevice) {
		return errors.New("iec61850.ied_name 和 logical_device 必须以字母开头，且只能包含字母、数字或下划线")
	}
	broker, err := url.Parse(cfg.MQTT.Broker)
	if err != nil || broker.Host == "" || (broker.Scheme != "tcp" && broker.Scheme != "mqtt" && broker.Scheme != "mqtts" && broker.Scheme != "tls") {
		return errors.New("mqtt.broker 必须是 tcp://、mqtt://、mqtts:// 或 tls:// 地址")
	}
	if broker.User != nil {
		return errors.New("mqtt.broker 不能包含账号或密码，请使用环境变量配置凭据")
	}
	if cfg.MQTT.PublishTopic == "" || strings.ContainsAny(cfg.MQTT.PublishTopic, "+#") {
		return errors.New("mqtt.publish_topic 不能为空且不能含通配符")
	}
	if cfg.MQTT.CommandTopic == "" || strings.ContainsAny(cfg.MQTT.CommandTopic, "+#") {
		return errors.New("mqtt.command_topic 不能为空且不能含通配符")
	}
	if cfg.MQTT.PasswordEnv != "" && cfg.MQTT.UsernameEnv == "" {
		return errors.New("设置 mqtt.password_env 时必须同时设置 mqtt.username_env")
	}
	return nil
}

func validIEC61850Name(value string) bool {
	if len(value) == 0 || len(value) > 64 {
		return false
	}
	for index, char := range []byte(value) {
		letter := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'
		digit := char >= '0' && char <= '9'
		if index == 0 && !letter {
			return false
		}
		if !letter && !digit && char != '_' {
			return false
		}
	}
	return true
}

func validateListenAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return errors.New("必须采用 host:port 格式")
	}
	if host != "" && host != "localhost" && net.ParseIP(host) == nil {
		return errors.New("host 必须是 IP 地址、localhost 或留空")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return errors.New("端口超出范围")
	}
	return nil
}

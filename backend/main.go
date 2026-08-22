package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type closer interface {
	Close() error
}

func main() {
	var configPath string
	var checkConfig bool
	var showVersion bool
	flag.StringVar(&configPath, "config", "", "配置文件路径")
	flag.BoolVar(&checkConfig, "check-config", false, "校验配置后退出")
	flag.BoolVar(&showVersion, "version", false, "显示版本后退出")
	flag.Parse()

	if showVersion {
		fmt.Println(appVersion)
		return
	}
	cfg, err := loadConfig(configPath)
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	if checkConfig {
		fmt.Printf("配置有效: name=%s web=%s modbus=%s s7=%s opcua=%s:%d iec61850=%s:%d mqtt=%s\n",
			cfg.Name, cfg.Web.Listen, cfg.Modbus.Listen, cfg.S7.Listen, cfg.OPCUA.ListenHost, cfg.OPCUA.Port,
			cfg.IEC61850.ListenHost, cfg.IEC61850.Port, cfg.MQTT.Broker)
		return
	}
	username, password, generated, err := ensureWebCredentials(cfg.Web)
	if err != nil {
		log.Fatalf("生成 Web 登录凭据: %v", err)
	}
	if generated {
		fmt.Printf("Web 管理端: http://%s\n临时账号: %s\n临时密码: %s\n", cfg.Web.Listen, username, password)
	}

	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	store := newStore(cfg)
	if cfg.DatabaseFile == "" {
		if err := store.LoadPointDefinitions(); err != nil {
			log.Fatalf("加载点位配置失败: %v", err)
		}
	}
	if err := store.OpenDatabase(); err != nil {
		log.Fatalf("打开 SQLite 数据库失败: %v", err)
	}

	ticker := time.NewTicker(cfg.tickDuration())
	defer ticker.Stop()
	go func() {
		for {
			select {
			case now := <-ticker.C:
				store.Tick(now)
			case <-ctx.Done():
				return
			}
		}
	}()

	services := make([]closer, 0, 7)
	services = append(services, store)
	start := func(service closer, err error) {
		if err != nil {
			for index := len(services) - 1; index >= 0; index-- {
				_ = services[index].Close()
			}
			log.Fatalf("启动服务失败: %v", err)
		}
		services = append(services, service)
	}

	modbusService, err := startModbusServer(ctx, cfg.Modbus, store)
	start(modbusService, err)
	s7Service, err := startS7Server(ctx, cfg.S7, store)
	start(s7Service, err)
	opcuaService, err := startOPCUAServer(ctx, cfg.OPCUA, store)
	start(opcuaService, err)
	iec61850Service, err := startIEC61850Server(ctx, cfg.IEC61850, store)
	start(iec61850Service, err)
	mqttService, err := startMQTTDevice(ctx, cfg.MQTT, store)
	start(mqttService, err)
	webService, err := startWebServer(ctx, cfg, store)
	start(webService, err)

	store.AddEvent("info", "system", "", "", "startup", "全部协议服务已启动")
	log.Printf("多协议物联网设备模拟器已启动 web=http://%s", cfg.Web.Listen)
	<-ctx.Done()
	log.Printf("正在停止多协议物联网设备模拟器")
	for index := len(services) - 1; index >= 0; index-- {
		if err := services[index].Close(); err != nil {
			log.Printf("停止服务: %v", err)
		}
	}
}

func ensureWebCredentials(cfg WebConfig) (username, password string, generated bool, err error) {
	username = os.Getenv(cfg.UsernameEnv)
	password = os.Getenv(cfg.PasswordEnv)
	if strings.TrimSpace(username) == "" {
		username = "local-admin"
		if err = os.Setenv(cfg.UsernameEnv, username); err != nil {
			return "", "", false, err
		}
	}
	if password == "" {
		if password, err = randomSecret(18); err != nil {
			return "", "", false, err
		}
		if err = os.Setenv(cfg.PasswordEnv, password); err != nil {
			return "", "", false, err
		}
		generated = true
	}
	if os.Getenv(cfg.SessionSecretEnv) == "" {
		secret, secretErr := randomSecret(32)
		if secretErr != nil {
			return "", "", false, secretErr
		}
		if err = os.Setenv(cfg.SessionSecretEnv, secret); err != nil {
			return "", "", false, err
		}
	}
	return username, password, generated, nil
}

func randomSecret(size int) (string, error) {
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

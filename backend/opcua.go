package main

import (
	"context"
	"fmt"
	"log"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/gopcua/opcua/id"
	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
)

const opcuaDeviceID = heatingStationDeviceID

type opcuaLogger struct{}

func (opcuaLogger) Debug(string, ...any) {}
func (opcuaLogger) Info(string, ...any)  {}
func (opcuaLogger) Warn(message string, args ...any) {
	log.Printf("OPC UA 警告: "+message, args...)
}
func (opcuaLogger) Error(message string, args ...any) {
	if strings.HasPrefix(message, "Duplicate reference type ") {
		return
	}
	log.Printf("OPC UA 错误: "+message, args...)
}

type opcuaService struct {
	server         *server.Server
	namespace      *server.MapNamespace
	aliasToPointID map[string]string
	store          *Store
	cancel         context.CancelFunc
	wg             sync.WaitGroup
	closeOnce      sync.Once
	closeErr       error
}

func opcuaPointAlias(point *Point) string {
	fallback := point.ID
	nodeID, err := ua.ParseNodeID(strings.TrimSpace(point.Address["opcua"]))
	if err != nil || nodeID.Namespace() != 2 || nodeID.Type() != ua.NodeIDTypeString {
		return fallback
	}
	if alias := strings.TrimSpace(nodeID.StringID()); alias != "" {
		return alias
	}
	return fallback
}

func opcuaPointMappings(points []*Point) (map[string]any, map[string]string) {
	data := make(map[string]any, len(points))
	aliasToPointID := make(map[string]string, len(points))
	for _, point := range points {
		if point == nil {
			continue
		}
		alias := opcuaPointAlias(point)
		if _, duplicate := aliasToPointID[alias]; duplicate {
			continue
		}
		data[alias] = point.Value
		aliasToPointID[alias] = point.ID
	}
	return data, aliasToPointID
}

func startOPCUAServer(parent context.Context, cfg OPCUAConfig, store *Store) (*opcuaService, error) {
	options := []server.Option{
		server.EnableSecurity("None", ua.MessageSecurityModeNone),
		server.EnableAuthMode(ua.UserTokenTypeAnonymous),
		server.EndPoint(cfg.ListenHost, cfg.Port),
		server.ServerName("IoT Device Simulator OPC UA Server"),
		server.ManufacturerName("Industrial Tools"),
		server.ProductName("Multi-protocol IoT Device Simulator"),
		server.SoftwareVersion(appVersion),
		server.SetLogger(opcuaLogger{}),
	}
	if cfg.EndpointHost != cfg.ListenHost {
		options = append(options, server.EndPoint(cfg.EndpointHost, cfg.Port))
	}

	opcServer := server.New(options...)
	metadata := server.NewMapNamespace(opcServer, "urn:iot-device-simulator:metadata")
	metadata.Data["name"] = "iot-device-simulator"
	metadata.Data["version"] = appVersion
	namespace := server.NewMapNamespace(opcServer, "urn:iot-device-simulator:heating-station")
	if namespace.ID() != 2 {
		return nil, fmt.Errorf("OPC UA namespace index=%d, expected 2", namespace.ID())
	}
	device, ok := store.DeviceSnapshot(opcuaDeviceID)
	if !ok {
		return nil, fmt.Errorf("OPC UA device model missing")
	}
	data, aliasToPointID := opcuaPointMappings(device.Points)
	for alias, value := range data {
		namespace.Data[alias] = value
	}

	rootNamespace, err := opcServer.Namespace(0)
	if err != nil {
		return nil, fmt.Errorf("get OPC UA root namespace: %w", err)
	}
	rootNamespace.Objects().AddRef(namespace.Objects(), id.HasComponent, true)

	runContext, cancel := context.WithCancel(parent)
	if err := opcServer.Start(runContext); err != nil {
		cancel()
		return nil, fmt.Errorf("listen OPC UA %s:%d: %w", cfg.ListenHost, cfg.Port, err)
	}
	service := &opcuaService{
		server:         opcServer,
		namespace:      namespace,
		aliasToPointID: aliasToPointID,
		store:          store,
		cancel:         cancel,
	}
	service.wg.Add(1)
	go service.syncLoop(runContext)
	store.AddEvent("info", "protocol", opcuaDeviceID, "", "opcua", fmt.Sprintf("OPC UA 服务监听 opc.tcp://%s:%d (namespace 2)", cfg.ListenHost, cfg.Port))
	log.Printf("OPC UA 服务监听 opc.tcp://%s:%d", cfg.ListenHost, cfg.Port)
	return service, nil
}

func (service *opcuaService) syncLoop(ctx context.Context) {
	defer service.wg.Done()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case key := <-service.namespace.ExternalNotification:
			value := service.namespace.GetValue(key)
			pointID, ok := service.aliasToPointID[key]
			if !ok {
				service.store.RecordRequest(opcuaDeviceID, "write", 0, 0, fmt.Errorf("unknown OPC UA alias %q", key))
				continue
			}
			if _, err := service.store.SetPoint(opcuaDeviceID, pointID, value, "opcua", true); err != nil {
				service.store.RecordRequest(opcuaDeviceID, "write", 0, 0, err)
				continue
			}
			service.store.RecordRequest(opcuaDeviceID, "write", 0, 0, nil)
		case <-ticker.C:
			device, ok := service.store.DeviceSnapshot(opcuaDeviceID)
			if !ok {
				continue
			}
			pointsByID := make(map[string]*Point, len(device.Points))
			for _, point := range device.Points {
				pointsByID[point.ID] = point
			}
			for alias, pointID := range service.aliasToPointID {
				point := pointsByID[pointID]
				if point == nil {
					continue
				}
				current := service.namespace.GetValue(alias)
				if !reflect.DeepEqual(current, point.Value) {
					service.namespace.SetValue(alias, point.Value)
				}
			}
		}
	}
}

func (service *opcuaService) Close() error {
	service.closeOnce.Do(func() {
		service.cancel()
		service.closeErr = service.server.Close()
		service.wg.Wait()
	})
	return service.closeErr
}

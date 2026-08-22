//go:build !linux || !cgo

package main

import (
	"context"
	"log"
)

type iec61850Service struct{}

func startIEC61850Server(_ context.Context, cfg IEC61850Config, store *Store) (*iec61850Service, error) {
	store.AddEvent("warn", "protocol", iec61850DeviceID, "", "iec61850", "IEC 61850 MMS 仅在 Linux + libIEC61850 环境启用")
	log.Printf("IEC 61850 MMS 在当前平台跳过 (listen %s:%d)", cfg.ListenHost, cfg.Port)
	return &iec61850Service{}, nil
}

func (service *iec61850Service) Close() error { return nil }

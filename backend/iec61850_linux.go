//go:build linux && cgo

package main

/*
#cgo CFLAGS: -I/opt/libiec61850-1.6.2/include
#cgo LDFLAGS: /opt/libiec61850-1.6.2/lib/libiec61850.a -lpthread

#include <stdlib.h>
#include <stdio.h>
#include "iec61850_server.h"
#include "iec61850_client.h"
#include "iec61850_dynamic_model.h"

#define GO_IEC61850_MEASUREMENT_COUNT 8

typedef struct {
    IedModel* model;
    IedServer server;
    DataAttribute* values[GO_IEC61850_MEASUREMENT_COUNT];
    DataAttribute* qualities[GO_IEC61850_MEASUREMENT_COUNT];
    DataAttribute* timestamps[GO_IEC61850_MEASUREMENT_COUNT];
} GoIEC61850Server;

static DataAttribute* goIEC61850Child(ModelNode* parent, const char* name) {
    return (DataAttribute*) ModelNode_getChild(parent, name);
}

static void goIEC61850SetString(IedServer server, DataObject* object, const char* name, const char* value) {
    DataAttribute* attribute = goIEC61850Child((ModelNode*) object, name);
    if (attribute != NULL)
        IedServer_updateVisibleStringAttributeValue(server, attribute, (char*) value);
}

static GoIEC61850Server* goIEC61850Create(const char* iedName, const char* logicalDevice, const char* listenHost, const char* version) {
    GoIEC61850Server* self = (GoIEC61850Server*) calloc(1, sizeof(GoIEC61850Server));
    if (self == NULL)
        return NULL;

    self->model = IedModel_create(iedName);
    if (self->model == NULL)
        goto fail;

    LogicalDevice* ld = LogicalDevice_create(logicalDevice, self->model);
    LogicalNode* lln0 = LogicalNode_create("LLN0", ld);
    CDC_ENS_create("Mod", (ModelNode*) lln0, 0);
    CDC_ENS_create("Beh", (ModelNode*) lln0, 0);
    CDC_ENS_create("Health", (ModelNode*) lln0, 0);
    DataObject* lln0Nameplate = CDC_LPL_create("NamPlt", (ModelNode*) lln0, CDC_OPTION_AC_LN0_M);

    LogicalNode* lphd1 = LogicalNode_create("LPHD1", ld);
    DataObject* physicalNameplate = CDC_DPL_create("PhyNam", (ModelNode*) lphd1,
        CDC_OPTION_DPL_SWREV | CDC_OPTION_DPL_MODEL);
    CDC_INS_create("PhyHealth", (ModelNode*) lphd1, 0);
    CDC_SPS_create("Proxy", (ModelNode*) lphd1, 0);

    LogicalNode* ggio1 = LogicalNode_create("GGIO1", ld);
    CDC_ENS_create("Mod", (ModelNode*) ggio1, 0);
    CDC_ENS_create("Beh", (ModelNode*) ggio1, 0);
    CDC_ENS_create("Health", (ModelNode*) ggio1, 0);
    DataObject* ggioNameplate = CDC_LPL_create("NamPlt", (ModelNode*) ggio1, 0);

    for (int index = 0; index < GO_IEC61850_MEASUREMENT_COUNT; index++) {
        char name[16];
        snprintf(name, sizeof(name), "AnIn%d", index + 1);
        DataObject* measurement = CDC_MV_create(name, (ModelNode*) ggio1, 0, false);
        self->values[index] = goIEC61850Child((ModelNode*) measurement, "mag.f");
        self->qualities[index] = goIEC61850Child((ModelNode*) measurement, "q");
        self->timestamps[index] = goIEC61850Child((ModelNode*) measurement, "t");
        if (self->values[index] == NULL || self->qualities[index] == NULL || self->timestamps[index] == NULL)
            goto fail;
    }

    self->server = IedServer_create(self->model);
    if (self->server == NULL)
        goto fail;

    IedServer_setLocalIpAddress(self->server, listenHost);
    IedServer_setWriteAccessPolicy(self->server, IEC61850_FC_DC, ACCESS_POLICY_DENY);
    IedServer_setWriteAccessPolicy(self->server, IEC61850_FC_CF, ACCESS_POLICY_DENY);
    IedServer_setWriteAccessPolicy(self->server, IEC61850_FC_SP, ACCESS_POLICY_DENY);

    goIEC61850SetString(self->server, lln0Nameplate, "vendor", "Industrial Tools");
    goIEC61850SetString(self->server, lln0Nameplate, "swRev", version);
    goIEC61850SetString(self->server, lln0Nameplate, "configRev", "1");
    goIEC61850SetString(self->server, physicalNameplate, "vendor", "Industrial Tools");
    goIEC61850SetString(self->server, physicalNameplate, "swRev", version);
    goIEC61850SetString(self->server, physicalNameplate, "model", "Heating Station Simulator");
    goIEC61850SetString(self->server, ggioNameplate, "vendor", "Industrial Tools");
    goIEC61850SetString(self->server, ggioNameplate, "swRev", version);
    return self;

fail:
    if (self->server != NULL)
        IedServer_destroy(self->server);
    if (self->model != NULL)
        IedModel_destroy(self->model);
    free(self);
    return NULL;
}

static int goIEC61850Start(GoIEC61850Server* self, int port) {
    IedServer_start(self->server, port);
    return IedServer_isRunning(self->server) ? 1 : 0;
}

static void goIEC61850Update(GoIEC61850Server* self, int index, float value, uint64_t timestampMs) {
    if (self == NULL || index < 0 || index >= GO_IEC61850_MEASUREMENT_COUNT)
        return;
    IedServer_lockDataModel(self->server);
    IedServer_updateFloatAttributeValue(self->server, self->values[index], value);
    IedServer_updateQuality(self->server, self->qualities[index], QUALITY_VALIDITY_GOOD);
    IedServer_updateUTCTimeAttributeValue(self->server, self->timestamps[index], timestampMs);
    IedServer_unlockDataModel(self->server);
}

static void goIEC61850Destroy(GoIEC61850Server* self) {
    if (self == NULL)
        return;
    if (self->server != NULL) {
        if (IedServer_isRunning(self->server))
            IedServer_stop(self->server);
        IedServer_destroy(self->server);
    }
    if (self->model != NULL)
        IedModel_destroy(self->model);
    free(self);
}

static int goIEC61850ReadFloat(const char* host, int port, const char* objectReference, float* result) {
    IedClientError error = IED_ERROR_UNKNOWN;
    IedConnection connection = IedConnection_create();
    if (connection == NULL)
        return 0;

    IedConnection_connect(connection, &error, host, port);
    if (error != IED_ERROR_OK) {
        IedConnection_destroy(connection);
        return 0;
    }

    MmsValue* value = IedConnection_readObject(connection, &error, objectReference, IEC61850_FC_MX);
    int success = 0;
    if (error == IED_ERROR_OK && value != NULL && MmsValue_getType(value) == MMS_FLOAT) {
        *result = MmsValue_toFloat(value);
        success = 1;
    }
    if (value != NULL)
        MmsValue_delete(value);
    IedConnection_close(connection);
    IedConnection_destroy(connection);
    return success;
}
*/
import "C"

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"
	"unsafe"
)

const iec61850SyncInterval = 250 * time.Millisecond

type iec61850Service struct {
	handle    *C.GoIEC61850Server
	cfg       IEC61850Config
	store     *Store
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	closeOnce sync.Once
}

func startIEC61850Server(parent context.Context, cfg IEC61850Config, store *Store) (*iec61850Service, error) {
	if len(iec61850Measurements) != int(C.GO_IEC61850_MEASUREMENT_COUNT) {
		return nil, fmt.Errorf("IEC 61850 点位数量不匹配")
	}
	for _, measurement := range iec61850Measurements {
		value, ok := store.PointValue(iec61850DeviceID, measurement.PointID)
		if _, err := toFloat(value); !ok || err != nil {
			return nil, fmt.Errorf("IEC 61850 点位 %s 不存在或不是数值", measurement.PointID)
		}
	}

	iedName := C.CString(cfg.IEDName)
	logicalDevice := C.CString(cfg.LogicalDevice)
	listenHost := C.CString(cfg.ListenHost)
	version := C.CString(appVersion)
	defer C.free(unsafe.Pointer(iedName))
	defer C.free(unsafe.Pointer(logicalDevice))
	defer C.free(unsafe.Pointer(listenHost))
	defer C.free(unsafe.Pointer(version))

	handle := C.goIEC61850Create(iedName, logicalDevice, listenHost, version)
	if handle == nil {
		return nil, fmt.Errorf("创建 IEC 61850 IED 模型失败")
	}
	service := &iec61850Service{handle: handle, cfg: cfg, store: store}
	if C.goIEC61850Start(handle, C.int(cfg.Port)) == 0 {
		C.goIEC61850Destroy(handle)
		return nil, fmt.Errorf("IEC 61850 MMS 监听 %s:%d 失败", cfg.ListenHost, cfg.Port)
	}
	service.sync(time.Now())
	if _, err := service.readFloat(iec61850ObjectReference(cfg, iec61850Measurements[0])); err != nil {
		C.goIEC61850Destroy(handle)
		return nil, fmt.Errorf("IEC 61850 MMS 自检失败: %w", err)
	}

	runContext, cancel := context.WithCancel(parent)
	service.cancel = cancel
	service.wg.Add(1)
	go service.syncLoop(runContext)
	endpoint := fmt.Sprintf("mms://%s:%d", cfg.ListenHost, cfg.Port)
	store.AddEvent("info", "protocol", iec61850DeviceID, "", "iec61850", "IEC 61850 MMS 服务监听 "+endpoint)
	log.Printf("IEC 61850 MMS 服务监听 %s domain=%s", endpoint, iec61850Domain(cfg))
	return service, nil
}

func (service *iec61850Service) sync(now time.Time) {
	for index, measurement := range iec61850Measurements {
		value, ok := service.store.PointValue(iec61850DeviceID, measurement.PointID)
		number, err := toFloat(value)
		if !ok || err != nil {
			continue
		}
		C.goIEC61850Update(service.handle, C.int(index), C.float(float32(number)), C.uint64_t(now.UnixMilli()))
	}
}

func (service *iec61850Service) syncLoop(ctx context.Context) {
	defer service.wg.Done()
	ticker := time.NewTicker(iec61850SyncInterval)
	defer ticker.Stop()
	for {
		select {
		case now := <-ticker.C:
			service.sync(now)
		case <-ctx.Done():
			return
		}
	}
}

func (service *iec61850Service) readFloat(objectReference string) (float32, error) {
	host := service.cfg.ListenHost
	if host == "0.0.0.0" {
		host = "127.0.0.1"
	} else if host == "::" {
		host = "::1"
	}
	cHost := C.CString(host)
	cReference := C.CString(objectReference)
	defer C.free(unsafe.Pointer(cHost))
	defer C.free(unsafe.Pointer(cReference))
	var value C.float
	if C.goIEC61850ReadFloat(cHost, C.int(service.cfg.Port), cReference, &value) == 0 {
		return 0, fmt.Errorf("读取 %s 失败", objectReference)
	}
	return float32(value), nil
}

func (service *iec61850Service) Close() error {
	service.closeOnce.Do(func() {
		service.cancel()
		service.wg.Wait()
		C.goIEC61850Destroy(service.handle)
		service.handle = nil
	})
	return nil
}

package main

import "fmt"

const iec61850DeviceID = heatingStationDeviceID

type iec61850Measurement struct {
	PointID    string
	DataObject string
}

var iec61850Measurements = []iec61850Measurement{
	{PointID: "m_001t", DataObject: "AnIn1"},
	{PointID: "m_002t", DataObject: "AnIn2"},
	{PointID: "m_001p", DataObject: "AnIn3"},
	{PointID: "m_002p", DataObject: "AnIn4"},
	{PointID: "m_003q", DataObject: "AnIn5"},
	{PointID: "m_003qc", DataObject: "AnIn6"},
	{PointID: "m_004t_1", DataObject: "AnIn7"},
	{PointID: "m_005t_1", DataObject: "AnIn8"},
}

func iec61850Domain(cfg IEC61850Config) string {
	return cfg.IEDName + cfg.LogicalDevice
}

func iec61850ObjectReference(cfg IEC61850Config, measurement iec61850Measurement) string {
	return fmt.Sprintf("%s/GGIO1.%s.mag.f", iec61850Domain(cfg), measurement.DataObject)
}

package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	heatingStationDeviceID           = "heating-station"
	heatingStationZones              = 2
	heatingStationPumps              = 3
	heatingStationPrimaryReturnZones = 5
	waterHeatCoefficient             = 0.0041868 // t/h * ℃ -> GJ/h
)

func newHeatingStation(cfg Config, now time.Time) *Device {
	host := cfg.PublicHost
	endpoints := map[string]string{
		"modbus":   fmt.Sprintf("tcp://%s:%s?unit_id=%d", host, portOf(cfg.Modbus.Listen), cfg.Modbus.UnitID),
		"s7":       fmt.Sprintf("s7://%s:%s?rack=%d&slot=%d&db=1", host, portOf(cfg.S7.Listen), cfg.S7.Rack, cfg.S7.Slot),
		"opcua":    fmt.Sprintf("opc.tcp://%s:%d?namespace=2", cfg.OPCUA.EndpointHost, cfg.OPCUA.Port),
		"iec61850": fmt.Sprintf("mms://%s:%d?domain=%s", host, cfg.IEC61850.Port, iec61850Domain(cfg.IEC61850)),
		"http":     fmt.Sprintf("http://%s:%s/api/v1/http-device/telemetry", host, portOf(cfg.Web.Listen)),
		"mqtt":     fmt.Sprintf("%s:%s · %s", host, portOf(cfg.MQTT.Broker), cfg.MQTT.PublishTopic),
	}
	device := &Device{
		ID:          heatingStationDeviceID,
		Name:        "一号热力站",
		Protocol:    "multi",
		Description: "一次侧与二次 1/2 区共用同一份数据，包含温压流热、阀泵控制、补水、能耗、累计量与报警联动",
		Endpoint:    "Modbus · S7 · OPC UA · IEC 61850 · HTTP · MQTT",
		Endpoints:   endpoints,
		Enabled:     true,
		Mode:        "auto",
		Fault:       "none",
	}

	seen := make(map[string]*Point)
	add := func(point *Point) {
		if _, exists := seen[point.ID]; exists {
			panic("duplicate heating-station point: " + point.ID)
		}
		seen[point.ID] = point
		point.UpdatedAt = now
		device.Points = append(device.Points, point)
	}
	f := func(id, name, category, unit string, value, minimum, maximum float64, writable bool) *Point {
		return newStationFloatPoint(id, name, category, unit, value, minimum, maximum, writable)
	}
	i := func(id, name, category, unit string, value int64, minimum, maximum float64, writable bool) *Point {
		return newStationIntPoint(id, name, category, unit, value, minimum, maximum, writable)
	}
	meta := func(point *Point, remark, logic string, dependencies ...string) *Point {
		point.Remark = remark
		point.Logic = logic
		point.DependsOn = append([]string(nil), dependencies...)
		return point
	}
	addr := func(point *Point, protocol, address string) *Point {
		point.Address[protocol] = address
		return point
	}

	add(meta(i("pid", "热力站pid", "基础信息", "", 10001, 1, math.MaxInt32, false),
		"目前的热力站一次侧是根据一次网中数据采集系统进行划分", "固定站点标识"))
	add(newStationStringPoint("aligntime", "采集时间", "基础信息", now.Format(time.RFC3339Nano), "timestamptz", "每个模拟 tick 对齐到当前采集时间"))

	add(addr(addr(meta(f("m_001t", "一次供温", "一次侧", "℃", 82, -50, 150, false), "", "由负荷、阀门换热能力和流量共同计算"), "modbus", "30001 / IR0 ×0.1"), "s7", "DB1.DBD0 / REAL"))
	add(meta(f("m_001t_n", "一次分区供温", "一次侧", "℃", 81.5, -50, 150, false), "分区有不同测点时使用", "映射二次1区对应的一次供温", "m_001t"))
	add(addr(addr(meta(f("m_002t", "一次回温", "一次侧", "℃", 55, -50, 150, false), "", "m_001t-m_003t", "m_001t", "m_003t"), "modbus", "30002 / IR1 ×0.1"), "s7", "DB1.DBD4 / REAL"))
	for zone := 1; zone <= heatingStationPrimaryReturnZones; zone++ {
		z := strconv.Itoa(zone)
		value := 54.7 - float64(zone-1)*0.2
		add(meta(f("m_002t_"+z, fmt.Sprintf("一次%d区回温", zone), "一次侧", "℃", value, -50, 150, false),
			"n=1..5；分区有不同测点时使用", fmt.Sprintf("映射第%d分区对应的一次回温", zone), "m_002t"))
	}
	add(addr(addr(meta(f("m_003t", "一次温差", "一次侧", "℃", 27, 0, 100, false), "", "m_001t-m_002t", "m_001t", "m_002t"), "modbus", "30003 / IR2 ×0.1"), "s7", "DB1.DBD8 / REAL"))

	add(addr(addr(meta(f("m_001p", "一次供压", "一次侧", "MPa", 0.72, 0, 5, false), "", "随一次瞬时流量变化", "m_003q"), "modbus", "30004 / IR3 ×0.001"), "s7", "DB1.DBD12 / REAL"))
	add(meta(f("m_001p_n", "一次分区供压", "一次侧", "MPa", 0.71, 0, 5, false), "分区有不同测点时使用", "m_001p-0.005", "m_001p"))
	add(addr(addr(meta(f("m_002p", "一次回压", "一次侧", "MPa", 0.48, 0, 5, false), "", "m_001p-m_003p/1000", "m_001p", "m_003p"), "modbus", "30005 / IR4 ×0.001"), "s7", "DB1.DBD16 / REAL"))
	add(meta(f("m_002p_n", "一次分区回压", "一次侧", "MPa", 0.47, 0, 5, false), "分区有不同测点时使用", "m_002p-0.005", "m_002p"))
	add(meta(f("m_017p", "改造供压", "一次侧", "MPa", 0.70, 0, 5, false), "", "m_001p-0.01", "m_001p"))
	add(meta(f("m_018p", "改造回压", "一次侧", "MPa", 0.47, 0, 5, false), "", "m_002p-0.01", "m_002p"))
	add(meta(f("m_001deltap", "改造压差", "一次侧", "kPa", 230, 0, 5000, false), "", "(m_017p-m_018p)×1000", "m_017p", "m_018p"))
	add(addr(addr(meta(f("m_003p", "压差", "一次侧", "kPa", 240, 0, 5000, false), "", "(m_001p-m_002p)×1000", "m_001p", "m_002p"), "modbus", "30006 / IR5 ×0.1"), "s7", "DB1.DBD20 / REAL"))

	add(meta(f("m_001q", "一次瞬时供水流量", "一次流量", "t/h", 95, 0, 10000, false), "", "由总瞬时热量和一次温差反算", "m_003qc", "m_003t"))
	add(meta(f("m_002q", "一次瞬时回水流量", "一次流量", "t/h", 94.7, 0, 10000, false), "", "m_001q×0.997", "m_001q"))
	add(addr(addr(meta(f("m_003q", "一次瞬时流量", "一次流量", "t/h", 95, 0, 10000, false), "有供回两个流量时取供流", "m_003q=m_001q", "m_001q"), "modbus", "30007 / IR6 ×0.1"), "s7", "DB1.DBD24 / REAL"))
	add(meta(f("m_003q_n", "一次分区瞬时流量", "一次流量", "t/h", 48, 0, 10000, false), "", "按二次1区热量占比分配 m_003q", "m_003q", "m_039qc_1"))
	add(meta(f("m_006q_n", "一次分区累计流量", "一次流量", "t", 285000, 0, 1e12, false), "", "上一值+m_003q_n×Δt", "m_003q_n"))

	add(meta(f("m_001qc", "一次瞬时供水热量", "一次热量", "GJ/h", 32.6, 0, 1e6, false), "收到热水的焓值", "0.0041868×m_001q×m_001t", "m_001q", "m_001t"))
	add(meta(f("m_002qc", "一次瞬时回水热量", "一次热量", "GJ/h", 21.8, 0, 1e6, false), "回给热源的热水焓值", "0.0041868×m_002q×m_002t", "m_002q", "m_002t"))
	add(addr(addr(meta(f("m_003qc", "一次瞬时热量", "一次热量", "GJ/h", 10.8, 0, 1e6, false), "一次侧净瞬时热量", "m_001qc-m_002qc", "m_001qc", "m_002qc"), "modbus", "30008 / IR7 ×0.01"), "s7", "DB1.DBD28 / REAL"))
	add(meta(f("m_003qc_n", "一次分区瞬时热量", "一次热量", "GJ/h", 5.4, 0, 1e6, false), "", "二次1区瞬时热量/换热效率", "m_039qc_1"))
	add(meta(f("m_006qc_n", "一次分区累计热量", "一次热量", "GJ", 83500, 0, 1e12, false), "", "上一值+m_003qc_n×Δt", "m_003qc_n"))

	for _, spec := range []struct {
		id, name, unit, remark, logic string
		value, max                    float64
	}{
		{"m_040q", "瞬时补水流量", "t/h", "", "各分区瞬时补水量之和", 0.45, 1000},
		{"m_079q", "累计补水流量", "t", "", "上一值+m_040q×Δt", 3400, 1e12},
		{"m_040q_sz", "瞬时市政补水流量", "t/h", "", "m_040q×0.85", 0.38, 1000},
		{"m_079q_sz", "累计市政补水流量", "t", "", "上一值+m_040q_sz×Δt", 2850, 1e12},
		{"m_090q", "一补二瞬时流量", "t/h", "", "m_040q×0.15", 0.07, 1000},
		{"m_091q", "一补二累计补水量", "t", "", "上一值+m_090q×Δt", 520, 1e12},
		{"m_090qc", "一补二瞬时热量", "GJ/h", "", "0.0041868×m_090q×(m_006t-m_007t)", 0.004, 1e5},
		{"m_091qc", "一补二累计补水热量", "GJ", "", "上一值+m_090qc×Δt", 210, 1e12},
		{"m_006t", "一补二供水温度", "℃", "", "二次分区供温加权均值", 58, 150},
		{"m_007t", "一补二回水温度", "℃", "", "二次分区回温加权均值", 42, 150},
		{"m_056qc", "热单耗", "W/m2", "", "m_003qc×277777.8/12000", 250, 1e5},
	} {
		add(meta(f(spec.id, spec.name, "补水与能效", spec.unit, spec.value, 0, spec.max, false), spec.remark, spec.logic))
	}

	for _, spec := range []struct {
		id, name, unit, logic string
		value, max            float64
	}{
		{"m_004qc", "累计供水热量", "GJ", "上一值+m_001qc×Δt", 230000, 1e12},
		{"m_005qc", "累计回水热量", "GJ", "上一值+m_002qc×Δt", 150000, 1e12},
		{"m_006qc", "累计热量", "GJ", "上一值+m_003qc×Δt", 80000, 1e12},
		{"m_004q", "累计供水流量", "t", "上一值+m_001q×Δt", 2350000, 1e12},
		{"m_005q", "累计回水流量", "t", "上一值+m_002q×Δt", 2342000, 1e12},
		{"m_006q", "累计流量", "t", "上一值+m_003q×Δt", 2350000, 1e12},
		{"m_003q_p", "旁通阀实测流量", "t/h", "m_003q×m_003opening_p/100×0.12", 2.3, 1e4},
	} {
		add(meta(f(spec.id, spec.name, "累计量", spec.unit, spec.value, 0, spec.max, false), "", spec.logic))
	}
	add(meta(f("m_001opening_p", "旁通阀目标开度设定值", "阀门", "%", 8, 0, 100, true), "", "控制目标；实际开度一阶迟滞跟随"))
	add(meta(f("m_003opening_p", "旁通阀实测开度", "阀门", "%", 8, 0, 100, false), "", "一阶迟滞跟随 m_001opening_p", "m_001opening_p"))

	for _, spec := range []struct {
		id, name string
		value    float64
	}{
		{"m_002energyconsu", "累计一次侧能耗", 38500},
		{"m_002energuconsu_1", "累计二次侧一区柜能耗", 28600},
		{"m_002energuconsu_2", "累计二次侧二区柜能耗", 25100},
		{"m_002energuconsu_3", "累计二次侧三区柜能耗", 0},
		{"m_002energyconsu_bs", "补水变频柜能耗", 4200},
		{"m_002energyconsu_jx", "检修柜能耗", 860},
		{"m_001elec", "电量", 97300},
		{"m_002elec", "二段电量", 46200},
	} {
		add(meta(f(spec.id, spec.name, "电耗", "kW.h", spec.value, 0, 1e12, false), "", "上一值+对应设备功率×Δt"))
	}
	add(meta(i("m_001sw", "积水报警信号", "报警", "", 0, 0, 1, false), "0为不报警", "水箱液位异常时置1", "m_001waterlevel"))
	add(meta(i("m_001ss", "烟感报警信号", "报警", "", 0, 0, 1, false), "0为不报警", "默认正常；故障场景可注入"))
	add(meta(f("m_019qc", "瞬时冷量", "能量", "GJ/h", 0, 0, 1e6, false), "", "供热工况为0"))
	add(meta(f("m_020qc", "累计冷量", "能量", "GJ", 0, 0, 1e12, false), "", "上一值+m_019qc×Δt", "m_019qc"))
	add(meta(f("m_021qc", "瞬时能量", "能量", "GJ/h", 10.8, 0, 1e6, false), "", "m_003qc+m_019qc", "m_003qc", "m_019qc"))
	add(meta(f("m_022qc", "累计能量", "能量", "GJ", 80000, 0, 1e12, false), "", "上一值+m_021qc×Δt", "m_021qc"))
	add(meta(i("m_aclostalarm", "市电状态", "报警", "", 0, 0, 1, false), "0:正常；1:故障", "offline 故障时置1"))
	add(meta(i("m_001com", "通信状态", "报警", "", 0, 0, 1, false), "0:正常；1:故障", "offline 故障时置1"))
	add(addr(meta(i("m_plc_control_mode", "下位控制模式", "控制", "", 1, 0, 1, true), "0:手动；1:自动", "与设备 mode 双向同步"), "modbus", "00001 / Coil0"))

	add(addr(meta(f("m_001opening", "给定一次供水阀门开度", "一次阀门", "%", 68, 0, 100, true), "一次侧调控总阀", "自动时按热负荷给定；直接写入后切换阀环手动"), "modbus", "40006 / HR5 ×0.1"))
	add(meta(f("m_002opening", "给定一次回水阀门开度", "一次阀门", "%", 68, 0, 100, true), "一次侧调控总阀", "默认跟随 m_001opening", "m_001opening"))
	add(meta(f("m_003opening", "一次供水阀门实际开度", "一次阀门", "%", 66, 0, 100, false), "一次侧调控总阀", "一阶迟滞跟随 m_001opening", "m_001opening"))
	add(meta(f("m_004opening", "一次回水阀门实际开度", "一次阀门", "%", 66, 0, 100, false), "一次侧调控总阀", "一阶迟滞跟随 m_002opening", "m_002opening"))
	add(meta(i("m_valve_controltype", "一次供水阀门控制状态", "一次阀门", "", 1, 0, 1, true), "0:手动；1:自动", "自动时由热负荷计算给定开度"))
	add(meta(f("m_005opening", "二次侧供水总阀门设定开度", "二次阀门", "%", 64, 0, 100, true), "", "各分区总阀设定开度加权均值"))
	add(meta(f("m_007opening", "二次侧供水总阀门实际开度", "二次阀门", "%", 63, 0, 100, false), "", "各分区总阀实际开度加权均值"))

	add(addr(meta(f("m_001f", "一次侧泵总设定频率", "一次泵", "Hz", 40, 0, 50, true), "", "自动时随一次瞬时流量调节；直接写入后下发各泵并退出泵回路智慧控制", "m_003q"), "modbus", "40005 / HR4 ×0.1"))
	add(meta(f("m_003f", "一次侧泵总实际频率", "一次泵", "Hz", 39.5, 0, 50, false), "", "运行泵实际频率均值"))
	for pump := 1; pump <= heatingStationPumps; pump++ {
		suffix := strconv.Itoa(pump)
		defaultFrequency := 40.0
		if pump == 3 {
			defaultFrequency = 0
		}
		add(meta(f("m_001f_"+suffix, fmt.Sprintf("一次侧%d#泵下发频率", pump), "一次泵", "Hz", defaultFrequency, 0, 50, true), "", "自动时跟随 m_001f", "m_001f"))
		add(meta(f("m_003f_"+suffix, fmt.Sprintf("一次侧%d#泵实际频率", pump), "一次泵", "Hz", defaultFrequency, 0, 50, false), "", "一阶迟滞跟随下发频率", "m_001f_"+suffix))
		add(meta(i("m_003pump_controllable_"+suffix, fmt.Sprintf("一次侧%d#泵是否由智慧大脑控制", pump), "一次泵", "", 1, 0, 1, true), "1为控制；0为不控制", "决定自动模式是否下发频率"))
		add(meta(f("m_003fpower_"+suffix, fmt.Sprintf("一次侧%d#泵实际功率", pump), "一次泵", "kW", 8, 0, 1000, false), "", "额定功率×(实际频率/50)^3", "m_003f_"+suffix))
		add(meta(f("m_003fi_"+suffix, fmt.Sprintf("一次侧%d#泵电流反馈", pump), "一次泵", "A", 14, 0, 2000, false), "兼容烟台加压泵字段", "功率/(√3×0.38×0.90)", "m_003fpower_"+suffix))
	}

	for zone := 1; zone <= heatingStationZones; zone++ {
		z := strconv.Itoa(zone)
		zoneName := fmt.Sprintf("二次%d区", zone)
		supplySet := 58.0 + float64(zone-1)*2
		dpSet := 115.0 + float64(zone-1)*10
		add(meta(i("m_plc_control_mode_"+z, zoneName+"下位控制模式", zoneName, "", 1, 0, 1, true), "0:手动；1:自动", "决定本分区阀泵是否闭环调节"))
		add(addr(addr(meta(f("m_004p_"+z, zoneName+"供压", zoneName, "MPa", 0.48, 0, 5, false), "二次分区", "m_005p_n+m_008p_n/1000"), "modbus", modbusAddressForZone(zone, "supply_pressure")), "s7", s7AddressForZone(zone, "supply_pressure")))
		add(addr(addr(meta(f("m_005p_"+z, zoneName+"回压", zoneName, "MPa", 0.36, 0, 5, false), "二次分区", "由流量形成回水基准压力"), "modbus", modbusAddressForZone(zone, "return_pressure")), "s7", s7AddressForZone(zone, "return_pressure")))
		add(addr(addr(meta(f("m_004t_"+z, zoneName+"供温", zoneName, "℃", supplySet-1, -50, 150, false), "二次分区", "受供温设定、总阀实际开度与换热惯性影响", "m_026t_"+z, "m_003opening_"+z), "modbus", modbusAddressForZone(zone, "supply_temperature")), "s7", s7AddressForZone(zone, "supply_temperature")))
		add(meta(f("m_004sett_"+z, zoneName+"设定供温", zoneName, "℃", supplySet, 20, 100, true), "二次分区", "与 m_026t_n 同步", "m_026t_"+z))
		add(addr(addr(meta(f("m_005t_"+z, zoneName+"回温", zoneName, "℃", 42+float64(zone-1), -50, 150, false), "二次分区", "由负荷、阀门换热能力和流量共同计算"), "modbus", modbusAddressForZone(zone, "return_temperature")), "s7", s7AddressForZone(zone, "return_temperature")))
		add(meta(f("m_008t_"+z, zoneName+"供回水温差", zoneName, "℃", 16, 0, 100, false), "二次分区", "m_004t_n-m_005t_n", "m_004t_"+z, "m_005t_"+z))
		add(meta(f("m_008p_"+z, zoneName+"供回压差", zoneName, "kPa", dpSet, 0, 5000, false), "二次分区", "泵频平方曲线×阀门阻力修正", "m_004p_"+z, "m_005p_"+z))
		add(addr(addr(meta(f("m_039q_"+z, zoneName+"瞬时流量", zoneName, "t/h", 65-float64(zone-1)*8, 0, 10000, false), "二次分区", "运行泵数×频率比×阀门流通系数，并按4秒水力惯性变化", "m_007f_"+z, "m_003opening_"+z), "modbus", modbusAddressForZone(zone, "flow")), "s7", s7AddressForZone(zone, "flow")))
		add(addr(addr(meta(f("m_039qc_"+z, zoneName+"瞬时热量", zoneName, "GJ/h", 4.4, 0, 1e6, false), "二次分区", "0.0041868×m_039q_n×m_008t_n", "m_039q_"+z, "m_008t_"+z), "modbus", modbusAddressForZone(zone, "heat")), "s7", s7AddressForZone(zone, "heat")))
		add(meta(f("m_078qc_"+z, zoneName+"累计热量", zoneName, "GJ", 42000-float64(zone-1)*5000, 0, 1e12, false), "二次分区", "上一值+m_039qc_n×Δt", "m_039qc_"+z))
		add(meta(f("m_078q_"+z, zoneName+"累计流量", zoneName, "t", 920000-float64(zone-1)*90000, 0, 1e12, false), "二次分区", "上一值+m_039q_n×Δt", "m_039q_"+z))

		add(addr(addr(meta(f("m_026t_"+z, "二次（末端）"+z+"区供温设定值", zoneName+"控制", "℃", supplySet, 20, 100, true), fmt.Sprintf("%s代表二次侧%d区", z, zone), "供温闭环目标；与 m_004sett_n 同步"), "modbus", modbusAddressForZone(zone, "temperature_setpoint")), "s7", s7AddressForZone(zone, "temperature_setpoint")))
		add(addr(addr(meta(f("m_027p_"+z, "二次（末端）"+z+"区供回压差设定值", zoneName+"控制", "kPa", dpSet, 20, 500, true), fmt.Sprintf("%s代表二次侧%d区", z, zone), "泵频闭环目标"), "modbus", modbusAddressForZone(zone, "pressure_setpoint")), "s7", s7AddressForZone(zone, "pressure_setpoint")))
		add(addr(addr(meta(f("m_001opening_"+z, zoneName+"总调控阀设定开度", zoneName+"阀门", "%", 65, 0, 100, true), "二次分区总调阀（位于一次侧）", "自动时按供温偏差调节；直接写入后切换本阀环手动"), "modbus", modbusAddressForZone(zone, "valve_setpoint")), "s7", s7AddressForZone(zone, "valve_setpoint")))
		add(meta(f("m_005opening_"+z, zoneName+"阀门开度给定值", zoneName+"阀门", "%", 65, 0, 100, true), "兼容分区阀门给定字段", "与 m_001opening_n 双向同步", "m_001opening_"+z))
		add(addr(addr(meta(f("m_003opening_"+z, zoneName+"总调控阀实际开度", zoneName+"阀门", "%", 64, 0, 100, false), "二次分区总调阀（位于一次侧）", "一阶迟滞跟随设定开度", "m_001opening_"+z), "modbus", modbusAddressForZone(zone, "valve_feedback")), "s7", s7AddressForZone(zone, "valve_feedback")))
		add(addr(meta(i("m_valve_controltype_"+z, zoneName+"总阀控制状态", zoneName+"阀门", "", 1, 0, 1, true), "0:手动；1:自动", "自动时由供温偏差调节"), "modbus", modbusAddressForZone(zone, "valve_auto")))
		add(meta(f("m_010opening_"+z, zoneName+"一补二阀门开度", zoneName+"阀门", "%", 12, 0, 100, true), "", "随分区补水需求变化"))
		add(meta(i("m_005safetyvalve_state_"+z, zoneName+"泄压阀状态", zoneName+"阀门", "", 0, 0, 1, false), "0关闭；1打开", "m_004p_n>0.85MPa 时打开", "m_004p_"+z))

		add(addr(addr(meta(f("m_005f_"+z, zoneName+"泵频率总设定值", zoneName+"循环泵", "Hz", 39, 0, 50, true), "", "自动时按压差偏差调节；直接写入后切换本区手动并下发各循环泵", "m_027p_"+z, "m_008p_"+z), "modbus", modbusAddressForZone(zone, "pump_setpoint")), "s7", s7AddressForZone(zone, "pump_setpoint")))
		add(addr(addr(meta(f("m_007f_"+z, zoneName+"泵频率反馈值", zoneName+"循环泵", "Hz", 38.5, 0, 50, false), "", "运行循环泵实际频率均值"), "modbus", modbusAddressForZone(zone, "pump_feedback")), "s7", s7AddressForZone(zone, "pump_feedback")))

		for valve := 1; valve <= 2; valve++ {
			v := strconv.Itoa(valve)
			add(meta(f("m_001opening_"+z+"_"+v, fmt.Sprintf("%s%d号调控阀设定开度", zoneName, valve), zoneName+"阀门", "%", 64+float64(valve-1)*2, 0, 100, true), "二次侧分区调阀（位于一次侧）", "自动时按分区总阀命令分配"))
			add(meta(f("m_003opening_"+z+"_"+v, fmt.Sprintf("%s%d号调控阀实际开度", zoneName, valve), zoneName+"阀门", "%", 63+float64(valve-1)*2, 0, 100, false), "二次侧分区调阀（位于一次侧）", "一阶迟滞跟随设定开度", "m_001opening_"+z+"_"+v))
			add(meta(i("m_valve_controllable_"+z+"_"+v, fmt.Sprintf("%s%d号调控阀是否由智慧大脑控制", zoneName, valve), zoneName+"阀门", "", 1, 0, 1, true), "1为控制；0为不控制", "决定自动模式是否分配阀位"))
		}

		for pump := 1; pump <= heatingStationPumps; pump++ {
			p := strconv.Itoa(pump)
			defaultFrequency := 39.0
			if pump == 3 {
				defaultFrequency = 0
			}
			add(meta(f("m_005f_"+z+"_"+p, fmt.Sprintf("%s%d#循环泵频率给定", zoneName, pump), zoneName+"循环泵", "Hz", defaultFrequency, 0, 50, true), "", "自动时由分区总设定频率分配", "m_005f_"+z))
			add(meta(f("m_007f_"+z+"_"+p, fmt.Sprintf("%s%d#循环泵实际频率", zoneName, pump), zoneName+"循环泵", "Hz", defaultFrequency, 0, 50, false), "", "一阶迟滞跟随频率给定", "m_005f_"+z+"_"+p))
			add(meta(f("m_007fpower_"+z+"_"+p, fmt.Sprintf("%s%d#循环泵实际功率", zoneName, pump), zoneName+"循环泵", "kW", 7, 0, 1000, false), "", "额定功率×(实际频率/50)^3", "m_007f_"+z+"_"+p))
			add(meta(f("m_005fi_"+z+"_"+p, fmt.Sprintf("%s%d#循环泵电流反馈", zoneName, pump), zoneName+"循环泵", "A", 12, 0, 2000, false), "烟台字段", "功率/(√3×0.38×0.90)", "m_007fpower_"+z+"_"+p))
			add(meta(i("m_state_pump_"+z+"_"+p, fmt.Sprintf("%s%d#循环泵状态", zoneName, pump), zoneName+"循环泵", "", boolInt(defaultFrequency > 5), 0, 1, false), "0停运；1运行", "实际频率>5Hz", "m_007f_"+z+"_"+p))

			add(meta(f("m_005f_bs_"+z+"_"+p, fmt.Sprintf("%s%d#补水泵频率给定", zoneName, pump), zoneName+"补水泵", "Hz", 0, 0, 50, true), "", "自动时按补水需求分配"))
			add(meta(f("m_007f_bs_"+z+"_"+p, fmt.Sprintf("%s%d#补水泵实际频率", zoneName, pump), zoneName+"补水泵", "Hz", 0, 0, 50, false), "", "一阶迟滞跟随频率给定", "m_005f_bs_"+z+"_"+p))
			add(meta(f("m_007fpower_bs_"+z+"_"+p, fmt.Sprintf("%s%d#补水泵实际功率", zoneName, pump), zoneName+"补水泵", "kW", 0, 0, 500, false), "", "额定功率×(实际频率/50)^3", "m_007f_bs_"+z+"_"+p))
			add(meta(f("m_005fi_bs_"+z+"_"+p, fmt.Sprintf("%s%d#补水泵电流反馈", zoneName, pump), zoneName+"补水泵", "A", 0, 0, 1000, false), "烟台字段", "功率/(√3×0.38×0.90)", "m_007fpower_bs_"+z+"_"+p))
			add(meta(i("m_state_bs_"+z+"_"+p, fmt.Sprintf("%s%d#补水泵状态", zoneName, pump), zoneName+"补水泵", "", 0, 0, 1, false), "0停运；1运行", "实际频率>5Hz", "m_007f_bs_"+z+"_"+p))
		}

		add(meta(f("m_040q_"+z, fmt.Sprintf("分区%d瞬时补水量", zone), zoneName+"补水", "t/h", 0.22, 0, 1000, false), "济南字段", "0.12+m_039q_n×0.0025+扰动", "m_039q_"+z))
		add(meta(f("m_079q_"+z, fmt.Sprintf("分区%d累计补水量", zone), zoneName+"补水", "t", 1700, 0, 1e12, false), "济南字段", "上一值+m_040q_n×Δt", "m_040q_"+z))
		add(meta(f("m_001elecpower_"+z, fmt.Sprintf("分区%d用电功率", zone), zoneName+"电耗", "kW", 15, 0, 1e5, false), "", "循环泵与补水泵功率之和"))
		add(meta(f("m_001elecsum_"+z, fmt.Sprintf("分区%d电表读数", zone), zoneName+"电耗", "kWh", 30000, 0, 1e12, false), "", "上一值+m_001elecpower_n×Δt", "m_001elecpower_"+z))
		add(meta(i("m_adjust_value_"+z, fmt.Sprintf("一二网联调二网%d区调试命令", zone), zoneName+"控制", "", 0, 0, 1, true), "0上调；1下调", "写入后将 m_026t_n 调整±0.5℃", "m_026t_"+z))
	}

	for pump := 1; pump <= 2; pump++ {
		p := strconv.Itoa(pump)
		add(meta(f("m_007f_bs_0_"+p, fmt.Sprintf("二次侧%d#补水泵实际频率", pump), "总补水泵", "Hz", 0, 0, 50, false), "0代表二次侧总补水泵", "各分区补水泵反馈最大值"))
		add(meta(f("m_007fpower_bs_0_"+p, fmt.Sprintf("二次侧%d#补水泵实际功率", pump), "总补水泵", "kW", 0, 0, 500, false), "", "各分区对应补水泵功率之和"))
	}

	add(meta(f("m_001waterlevel", "水箱液位", "补水与报警", "m", 1.65, 0, 5, false), "", "补水与系统泄漏的质量平衡"))
	add(meta(f("m_001elecpower", "站点用电功率", "电耗", "kW", 42, 0, 1e5, false), "", "一次泵+各分区循环泵+补水泵功率"))

	for _, spec := range []struct {
		id, name, unit, logic string
		value, max            float64
	}{
		{"m_003qcbh", "一网板换二次侧瞬时热量", "GJ/h", "m_003qc×55%", 5.9, 1e6},
		{"m_006qcbh", "一网板换二次侧累计热量", "GJ", "上一值+m_003qcbh×Δt", 42000, 1e12},
		{"m_003qbh", "一网板换二次侧瞬时流量", "t/h", "m_003q×55%", 52, 1e5},
		{"m_001tbh", "一网板换二次侧瞬时供温", "℃", "m_001t-1", 81, 150},
		{"m_003qcdb", "地热一级板换瞬时热量", "GJ/h", "m_003qc×30%", 3.2, 1e6},
		{"m_006qcdb", "地热一级板换累计热量", "GJ", "上一值+m_003qcdb×Δt", 25000, 1e12},
		{"m_003qdb", "地热一级板换瞬时流量", "t/h", "m_003q×30%", 28, 1e5},
		{"m_001tdb", "地热一级板换瞬时供温", "℃", "m_001t-4", 78, 150},
		{"m_003qcdr", "自有热源瞬时热量", "GJ/h", "m_003qc×15%", 1.6, 1e6},
		{"m_006qcdr", "自有热源累计热量", "GJ", "上一值+m_003qcdr×Δt", 13000, 1e12},
		{"m_003qdr", "自有热源瞬时流量", "GJ/h", "按原表单位保留；值取 m_003qc×15%", 1.6, 1e6},
		{"m_001tdr", "自有热源瞬时供温", "℃", "m_001t-2", 80, 150},
		{"m_002tdr", "地热及一级板换二次侧回温", "℃", "m_002t+1", 56, 150},
	} {
		add(meta(f(spec.id, spec.name, "复合热源", spec.unit, spec.value, 0, spec.max, false), "复合热源扩展点位", spec.logic))
	}
	add(meta(i("report_interval", "MQTT上报周期", "模拟器", "s", 2, 1, 60, true), "模拟器内部控制点，不写入业务数据库", "MQTT 遥测发布周期"))
	for _, measurement := range iec61850Measurements {
		seen[measurement.PointID].Address["iec61850"] = iec61850ObjectReference(cfg.IEC61850, measurement) + " [MX]"
	}

	return device
}

func newStationFloatPoint(id, name, category, unit string, value, minimum, maximum float64, writable bool) *Point {
	return &Point{
		ID: id, Name: name, Category: category, Type: "float", DatabaseType: "numeric",
		Unit: unit, Value: value, Writable: writable, Auto: !writable, Quality: "good",
		Address: stationAddresses(id, writable), Min: f64(minimum), Max: f64(maximum),
	}
}

func newStationIntPoint(id, name, category, unit string, value int64, minimum, maximum float64, writable bool) *Point {
	return &Point{
		ID: id, Name: name, Category: category, Type: "integer", DatabaseType: "int",
		Unit: unit, Value: value, Writable: writable, Auto: !writable, Quality: "good",
		Address: stationAddresses(id, writable), Min: f64(minimum), Max: f64(maximum),
	}
}

func newStationStringPoint(id, name, category, value, databaseType, logic string) *Point {
	return &Point{
		ID: id, Name: name, Category: category, Type: "string", DatabaseType: databaseType,
		Value: value, Writable: false, Auto: true, Quality: "good",
		Address: stationAddresses(id, false), Logic: logic,
	}
}

func stationAddresses(id string, writable bool) map[string]string {
	httpAddress := "telemetry." + id
	mqttAddress := "telemetry." + id
	if writable {
		httpAddress += " / control." + id
		mqttAddress += " / command." + id
	}
	return map[string]string{
		"database": id,
		"http":     httpAddress,
		"mqtt":     mqttAddress,
		"opcua":    "ns=2;s=" + id,
	}
}

func modbusAddressForZone(zone int, kind string) string {
	if zone != 1 {
		return "通过 OPC UA / HTTP / MQTT 暴露"
	}
	return map[string]string{
		"supply_temperature":   "30009 / IR8 ×0.1",
		"return_temperature":   "30010 / IR9 ×0.1",
		"supply_pressure":      "30011 / IR10 ×0.001",
		"return_pressure":      "30012 / IR11 ×0.001",
		"flow":                 "30013 / IR12 ×0.1",
		"heat":                 "30014 / IR13 ×0.01",
		"valve_feedback":       "30015 / IR14 ×0.1",
		"pump_feedback":        "30016 / IR15 ×0.1",
		"temperature_setpoint": "40001 / HR0 ×0.1",
		"pressure_setpoint":    "40002 / HR1 ×0.1",
		"valve_setpoint":       "40003 / HR2 ×0.1",
		"pump_setpoint":        "40004 / HR3 ×0.1",
		"valve_auto":           "00002 / Coil1",
	}[kind]
}

func s7AddressForZone(zone int, kind string) string {
	if zone != 1 {
		return "通过 OPC UA / HTTP / MQTT 暴露"
	}
	return map[string]string{
		"supply_temperature":   "DB1.DBD32 / REAL",
		"return_temperature":   "DB1.DBD36 / REAL",
		"supply_pressure":      "DB1.DBD40 / REAL",
		"return_pressure":      "DB1.DBD44 / REAL",
		"flow":                 "DB1.DBD48 / REAL",
		"heat":                 "DB1.DBD52 / REAL",
		"valve_feedback":       "DB1.DBD56 / REAL",
		"pump_feedback":        "DB1.DBD60 / REAL",
		"temperature_setpoint": "DB1.DBD64 / REAL",
		"pressure_setpoint":    "DB1.DBD68 / REAL",
		"valve_setpoint":       "DB1.DBD72 / REAL",
		"pump_setpoint":        "DB1.DBD76 / REAL",
	}[kind]
}

func boolInt(value bool) int64 {
	if value {
		return 1
	}
	return 0
}

func (store *Store) updateHeatingStationLocked(now time.Time, elapsed time.Duration) {
	device := store.byID[heatingStationDeviceID]
	points := store.points[heatingStationDeviceID]
	if device == nil || points == nil {
		return
	}

	dt := elapsed.Seconds()
	if dt <= 0 || dt > 5 {
		dt = 0.5
	}
	hours := dt / 3600
	setStationValue(points, "aligntime", now.Format(time.RFC3339Nano), now)
	offline := !device.Enabled || device.Fault == "offline"
	setStationInt(points, "m_aclostalarm", boolInt(offline), now)
	setStationInt(points, "m_001com", boolInt(offline), now)
	if offline || device.Fault == "stale" {
		return
	}

	automatic := device.Mode == "auto"
	setStationInt(points, "m_plc_control_mode", boolInt(automatic), now)
	seconds := float64(now.UnixMilli()) / 1000
	load := 0.72 + 0.13*math.Sin(seconds/70) + 0.04*math.Sin(seconds/19)
	if store.scenario == "high-load" {
		load = 1.22 + 0.06*math.Sin(seconds/13)
	}
	if device.Fault == "noisy" {
		load += 0.045 * math.Sin(seconds*2.73)
	}
	load = clamp(load, 0.35, 1.35)

	totalSecondaryHeat := 0.0
	totalSecondaryFlow := 0.0
	totalZonePower := 0.0
	totalMakeup := 0.0
	weightedSupply := 0.0
	weightedReturn := 0.0
	zoneHeats := make([]float64, heatingStationZones)
	zoneFlows := make([]float64, heatingStationZones)
	zonePowers := make([]float64, heatingStationZones)

	for zone := 1; zone <= heatingStationZones; zone++ {
		z := strconv.Itoa(zone)
		zoneAutomatic := automatic && stationInt(points, "m_plc_control_mode_"+z) == 1
		supplySetpoint := stationNumber(points, "m_026t_"+z)
		setStationFloat(points, "m_004sett_"+z, supplySetpoint, now)
		currentSupply := stationNumber(points, "m_004t_"+z)
		currentReturn := stationNumber(points, "m_005t_"+z)

		valveCommand := stationNumber(points, "m_001opening_"+z)
		valveAutomatic := stationInt(points, "m_valve_controltype_"+z) == 1
		if zoneAutomatic && valveAutomatic {
			targetValve := clamp(18+46*load+(supplySetpoint-currentSupply)*6.5, 5, 100)
			valveCommand = approach(valveCommand, targetValve, 8, dt)
			setStationFloat(points, "m_001opening_"+z, valveCommand, now)
		}
		setStationFloat(points, "m_005opening_"+z, valveCommand, now)
		valveActual := approach(stationNumber(points, "m_003opening_"+z), valveCommand, 5, dt)
		setStationFloat(points, "m_003opening_"+z, valveActual, now)

		branchValveTotal := 0.0
		for valve := 1; valve <= 2; valve++ {
			v := strconv.Itoa(valve)
			commandID := "m_001opening_" + z + "_" + v
			actualID := "m_003opening_" + z + "_" + v
			command := stationNumber(points, commandID)
			if zoneAutomatic && stationInt(points, "m_valve_controllable_"+z+"_"+v) == 1 {
				offset := -2.0
				if valve == 2 {
					offset = 2
				}
				command = clamp(valveCommand+offset, 0, 100)
				setStationFloat(points, commandID, command, now)
			}
			branchActual := approach(stationNumber(points, actualID), command, 5.5, dt)
			setStationFloat(points, actualID, branchActual, now)
			branchValveTotal += branchActual
		}
		effectiveValveActual := 0.60*valveActual + 0.40*(branchValveTotal/2)

		pumpSetpoint := stationNumber(points, "m_005f_"+z)
		currentDP := stationNumber(points, "m_008p_"+z)
		dpSetpoint := stationNumber(points, "m_027p_"+z)
		if zoneAutomatic {
			targetFrequency := clamp(26+13*load+(dpSetpoint-currentDP)*0.10, 18, 50)
			pumpSetpoint = approach(pumpSetpoint, targetFrequency, 7, dt)
			setStationFloat(points, "m_005f_"+z, pumpSetpoint, now)
		}

		activePumps := 1
		if load > 0.58 {
			activePumps = 2
		}
		if load > 1.08 {
			activePumps = 3
		}
		frequencySum := 0.0
		runningPumps := 0
		zonePower := 0.0
		for pump := 1; pump <= heatingStationPumps; pump++ {
			p := strconv.Itoa(pump)
			commandID := "m_005f_" + z + "_" + p
			actualID := "m_007f_" + z + "_" + p
			command := stationNumber(points, commandID)
			if zoneAutomatic {
				if pump <= activePumps {
					command = pumpSetpoint
				} else {
					command = 0
				}
				setStationFloat(points, commandID, command, now)
			}
			actual := approach(stationNumber(points, actualID), command, 4, dt)
			if actual < 0.05 {
				actual = 0
			}
			setStationFloat(points, actualID, actual, now)
			running := actual > 5
			setStationInt(points, "m_state_pump_"+z+"_"+p, boolInt(running), now)
			power := 18 * math.Pow(actual/50, 3)
			if !running {
				power = 0
			}
			setStationFloat(points, "m_007fpower_"+z+"_"+p, power, now)
			setStationFloat(points, "m_005fi_"+z+"_"+p, power/(math.Sqrt(3)*0.38*0.90), now)
			zonePower += power
			if running {
				frequencySum += actual
				runningPumps++
			}
		}
		averageFrequency := 0.0
		if runningPumps > 0 {
			averageFrequency = frequencySum / float64(runningPumps)
		}
		setStationFloat(points, "m_007f_"+z, averageFrequency, now)

		valveFraction := clamp(effectiveValveActual/100, 0, 1)
		frequencyRatio := clamp(averageFrequency/50, 0, 1)
		flowTarget := 0.0
		if runningPumps > 0 && averageFrequency > 1 && effectiveValveActual > 0.2 {
			flowTarget = float64(runningPumps) * 52 * frequencyRatio * math.Pow(valveFraction, 0.62)
		}
		zoneFlow := approach(stationNumber(points, "m_039q_"+z), flowTarget, 4, dt)
		if zoneFlow < 0.01 {
			zoneFlow = 0
		}

		dpTarget := 0.0
		if averageFrequency > 1 {
			dpTarget = 210 * math.Pow(frequencyRatio, 2) * (1 - 0.36*valveFraction)
		}
		dp := approach(currentDP, dpTarget, 3, dt)
		returnPressureTarget := 0.31 + zoneFlow*0.00035 + float64(zone-1)*0.012
		returnPressure := approach(stationNumber(points, "m_005p_"+z), returnPressureTarget, 5, dt)
		supplyPressure := returnPressure + dp/1000
		setStationFloat(points, "m_005p_"+z, returnPressure, now)
		setStationFloat(points, "m_004p_"+z, supplyPressure, now)
		setStationFloat(points, "m_008p_"+z, dp, now)

		transferFactor := 0.10 + 0.90*math.Sqrt(valveFraction)
		primaryTemperatureAvailable := stationNumber(points, "m_001t") - 3
		targetSupplyLimit := math.Min(supplySetpoint, primaryTemperatureAvailable)
		targetSupply := currentReturn + (targetSupplyLimit-currentReturn)*transferFactor
		supplyTemperature := approach(currentSupply, targetSupply, 12, dt)

		designHeat := (4.6 + float64(zone)*0.45) * load * (0.18 + 0.82*valveFraction)
		availableHeat := waterHeatCoefficient * zoneFlow * 25
		targetHeat := math.Min(designHeat, availableHeat)
		returnTarget := supplyTemperature
		if zoneFlow > 0.2 {
			targetDelta := targetHeat / (waterHeatCoefficient * zoneFlow)
			returnTarget = math.Max(22, supplyTemperature-targetDelta)
		}
		returnTemperature := approach(currentReturn, returnTarget, 18, dt)
		deltaTemperature := math.Max(0, supplyTemperature-returnTemperature)
		heat := waterHeatCoefficient * zoneFlow * deltaTemperature
		setStationFloat(points, "m_004t_"+z, supplyTemperature, now)
		setStationFloat(points, "m_005t_"+z, returnTemperature, now)
		setStationFloat(points, "m_008t_"+z, deltaTemperature, now)
		setStationFloat(points, "m_039q_"+z, zoneFlow, now)
		setStationFloat(points, "m_039qc_"+z, heat, now)
		integrateStation(points, "m_078q_"+z, zoneFlow, hours, now)
		integrateStation(points, "m_078qc_"+z, heat, hours, now)

		makeupFlow := clamp(0.10+zoneFlow*0.0023+0.018*math.Sin(seconds/31+float64(zone)), 0, 5)
		setStationFloat(points, "m_040q_"+z, makeupFlow, now)
		integrateStation(points, "m_079q_"+z, makeupFlow, hours, now)
		makeupPower := 0.0
		for pump := 1; pump <= heatingStationPumps; pump++ {
			p := strconv.Itoa(pump)
			commandID := "m_005f_bs_" + z + "_" + p
			actualID := "m_007f_bs_" + z + "_" + p
			command := stationNumber(points, commandID)
			if zoneAutomatic {
				if pump == 1 && makeupFlow > 0.12 {
					command = clamp(22+makeupFlow*25, 0, 45)
				} else {
					command = 0
				}
				setStationFloat(points, commandID, command, now)
			}
			actual := approach(stationNumber(points, actualID), command, 4, dt)
			if actual < 0.05 {
				actual = 0
			}
			setStationFloat(points, actualID, actual, now)
			running := actual > 5
			setStationInt(points, "m_state_bs_"+z+"_"+p, boolInt(running), now)
			power := 5.5 * math.Pow(actual/50, 3)
			if !running {
				power = 0
			}
			setStationFloat(points, "m_007fpower_bs_"+z+"_"+p, power, now)
			setStationFloat(points, "m_005fi_bs_"+z+"_"+p, power/(math.Sqrt(3)*0.38*0.86), now)
			makeupPower += power
		}
		zonePower += makeupPower
		setStationFloat(points, "m_001elecpower_"+z, zonePower, now)
		integrateStation(points, "m_001elecsum_"+z, zonePower, hours, now)
		setStationInt(points, "m_005safetyvalve_state_"+z, boolInt(supplyPressure > 0.85), now)
		setStationFloat(points, "m_010opening_"+z, clamp(8+makeupFlow*16, 0, 100), now)

		zoneHeats[zone-1] = heat
		zoneFlows[zone-1] = zoneFlow
		zonePowers[zone-1] = zonePower
		totalSecondaryHeat += heat
		totalSecondaryFlow += zoneFlow
		totalZonePower += zonePower
		totalMakeup += makeupFlow
		weightedSupply += supplyTemperature * zoneFlow
		weightedReturn += returnTemperature * zoneFlow
	}
	primaryHeatDemand := totalSecondaryHeat / 0.93
	desiredPrimaryDelta := 22 + 3*load
	desiredPrimaryFlow := 0.0
	if desiredPrimaryDelta > 0 {
		desiredPrimaryFlow = primaryHeatDemand / (waterHeatCoefficient * desiredPrimaryDelta)
	}
	primarySupplyTarget := 76 + 7.5*load + 0.35*math.Sin(seconds/37)
	primarySupply := approach(stationNumber(points, "m_001t"), primarySupplyTarget, 24, dt)

	primaryValveCommand := stationNumber(points, "m_001opening")
	if automatic && stationInt(points, "m_valve_controltype") == 1 {
		primaryValveCommand = approach(primaryValveCommand, clamp(18+desiredPrimaryFlow*0.82, 15, 100), 8, dt)
		setStationFloat(points, "m_001opening", primaryValveCommand, now)
		setStationFloat(points, "m_002opening", primaryValveCommand, now)
	}
	primarySupplyValve := approach(stationNumber(points, "m_003opening"), stationNumber(points, "m_001opening"), 5, dt)
	primaryReturnValve := approach(stationNumber(points, "m_004opening"), stationNumber(points, "m_002opening"), 5, dt)
	setStationFloat(points, "m_003opening", primarySupplyValve, now)
	setStationFloat(points, "m_004opening", primaryReturnValve, now)

	primaryPumpSetpoint := stationNumber(points, "m_001f")
	primaryPumpAutomatic := false
	for pump := 1; pump <= heatingStationPumps; pump++ {
		if stationInt(points, "m_003pump_controllable_"+strconv.Itoa(pump)) == 1 {
			primaryPumpAutomatic = true
			break
		}
	}
	if automatic && primaryPumpAutomatic {
		primaryPumpSetpoint = approach(primaryPumpSetpoint, clamp(25+desiredPrimaryFlow*0.24, 24, 50), 7, dt)
		setStationFloat(points, "m_001f", primaryPumpSetpoint, now)
	}
	primaryActive := 1
	if desiredPrimaryFlow > 42 {
		primaryActive = 2
	}
	if desiredPrimaryFlow > 92 {
		primaryActive = 3
	}
	primaryFrequencySum := 0.0
	primaryRunning := 0
	primaryPower := 0.0
	for pump := 1; pump <= heatingStationPumps; pump++ {
		p := strconv.Itoa(pump)
		commandID := "m_001f_" + p
		actualID := "m_003f_" + p
		command := stationNumber(points, commandID)
		if automatic && stationInt(points, "m_003pump_controllable_"+p) == 1 {
			if pump <= primaryActive {
				command = primaryPumpSetpoint
			} else {
				command = 0
			}
			setStationFloat(points, commandID, command, now)
		}
		actual := approach(stationNumber(points, actualID), command, 4, dt)
		if actual < 0.05 {
			actual = 0
		}
		setStationFloat(points, actualID, actual, now)
		power := 22 * math.Pow(actual/50, 3)
		if actual <= 5 {
			power = 0
		} else {
			primaryFrequencySum += actual
			primaryRunning++
		}
		setStationFloat(points, "m_003fpower_"+p, power, now)
		setStationFloat(points, "m_003fi_"+p, power/(math.Sqrt(3)*0.38*0.90), now)
		primaryPower += power
	}
	primaryAverageFrequency := 0.0
	if primaryRunning > 0 {
		primaryAverageFrequency = primaryFrequencySum / float64(primaryRunning)
	}
	setStationFloat(points, "m_003f", primaryAverageFrequency, now)

	bypassCommand := stationNumber(points, "m_001opening_p")
	bypassActual := approach(stationNumber(points, "m_003opening_p"), bypassCommand, 6, dt)
	setStationFloat(points, "m_003opening_p", bypassActual, now)
	effectivePrimaryValve := math.Min(primarySupplyValve, primaryReturnValve)
	primaryValveFraction := clamp(effectivePrimaryValve/100, 0, 1)
	primaryFrequencyRatio := clamp(primaryAverageFrequency/50, 0, 1)
	primaryFlowTarget := 0.0
	if primaryRunning > 0 && effectivePrimaryValve > 0.2 {
		primaryFlowTarget = float64(primaryRunning) * 48 * primaryFrequencyRatio * math.Pow(primaryValveFraction, 0.62)
	}
	primaryFlow := approach(stationNumber(points, "m_003q"), primaryFlowTarget, 5, dt)
	if primaryFlow < 0.01 {
		primaryFlow = 0
	}
	bypassFlow := primaryFlow * clamp(bypassActual/100, 0, 1) * 0.18
	thermalFlow := math.Max(0, primaryFlow-bypassFlow)
	primaryHeatCapacity := waterHeatCoefficient * thermalFlow * 32
	primaryTargetHeat := math.Min(primaryHeatDemand, primaryHeatCapacity)
	primaryReturnTarget := primarySupply
	if primaryFlow > 0.2 {
		primaryReturnTarget = primarySupply - primaryTargetHeat/(waterHeatCoefficient*primaryFlow*0.997)
	}
	primaryReturn := approach(stationNumber(points, "m_002t"), primaryReturnTarget, 18, dt)

	primaryHead := 0.0
	if primaryAverageFrequency > 1 {
		primaryHead = 0.45 * math.Pow(primaryFrequencyRatio, 2) * (1 - 0.28*primaryValveFraction)
	}
	returnPressureTarget := 0.45 + primaryFlow*0.00018
	returnPressure := approach(stationNumber(points, "m_002p"), returnPressureTarget, 5, dt)
	supplyPressure := returnPressure + primaryHead

	setStationFloat(points, "m_001t", primarySupply, now)
	setStationFloat(points, "m_002t", primaryReturn, now)
	setStationFloat(points, "m_003t", math.Max(0, primarySupply-primaryReturn), now)
	setStationFloat(points, "m_001t_n", primarySupply-0.4, now)
	for zone := 1; zone <= heatingStationPrimaryReturnZones; zone++ {
		offset := 0.3 + float64(zone-1)*0.2
		setStationFloat(points, "m_002t_"+strconv.Itoa(zone), primaryReturn-offset, now)
	}
	setStationFloat(points, "m_001p", supplyPressure, now)
	setStationFloat(points, "m_002p", returnPressure, now)
	setStationFloat(points, "m_003p", (supplyPressure-returnPressure)*1000, now)
	setStationFloat(points, "m_001p_n", supplyPressure-0.006, now)
	setStationFloat(points, "m_002p_n", returnPressure-0.006, now)
	setStationFloat(points, "m_017p", supplyPressure-0.012, now)
	setStationFloat(points, "m_018p", returnPressure-0.010, now)
	setStationFloat(points, "m_001deltap", (stationNumber(points, "m_017p")-stationNumber(points, "m_018p"))*1000, now)

	returnFlow := primaryFlow * 0.997
	setStationFloat(points, "m_001q", primaryFlow, now)
	setStationFloat(points, "m_002q", returnFlow, now)
	setStationFloat(points, "m_003q", primaryFlow, now)
	setStationFloat(points, "m_003q_p", bypassFlow, now)
	partitionRatio := 0.5
	if totalSecondaryHeat > 0 {
		partitionRatio = zoneHeats[0] / totalSecondaryHeat
	}
	setStationFloat(points, "m_003q_n", primaryFlow*partitionRatio, now)
	supplyEnthalpy := waterHeatCoefficient * primaryFlow * primarySupply
	returnEnthalpy := waterHeatCoefficient * returnFlow * primaryReturn
	netHeat := math.Max(0, supplyEnthalpy-returnEnthalpy)
	setStationFloat(points, "m_001qc", supplyEnthalpy, now)
	setStationFloat(points, "m_002qc", returnEnthalpy, now)
	setStationFloat(points, "m_003qc", netHeat, now)
	setStationFloat(points, "m_003qc_n", netHeat*partitionRatio, now)

	integrateStation(points, "m_004q", primaryFlow, hours, now)
	integrateStation(points, "m_005q", returnFlow, hours, now)
	integrateStation(points, "m_006q", primaryFlow, hours, now)
	integrateStation(points, "m_006q_n", primaryFlow*partitionRatio, hours, now)
	integrateStation(points, "m_004qc", supplyEnthalpy, hours, now)
	integrateStation(points, "m_005qc", returnEnthalpy, hours, now)
	integrateStation(points, "m_006qc", netHeat, hours, now)
	integrateStation(points, "m_006qc_n", netHeat*partitionRatio, hours, now)
	setStationFloat(points, "m_040q", totalMakeup, now)
	setStationFloat(points, "m_040q_sz", totalMakeup*0.85, now)
	setStationFloat(points, "m_090q", totalMakeup*0.15, now)
	integrateStation(points, "m_079q", totalMakeup, hours, now)
	integrateStation(points, "m_079q_sz", totalMakeup*0.85, hours, now)
	integrateStation(points, "m_091q", totalMakeup*0.15, hours, now)
	if totalSecondaryFlow > 0 {
		setStationFloat(points, "m_006t", weightedSupply/totalSecondaryFlow, now)
		setStationFloat(points, "m_007t", weightedReturn/totalSecondaryFlow, now)
	}
	makeupHeat := waterHeatCoefficient * stationNumber(points, "m_090q") * math.Max(0, stationNumber(points, "m_006t")-stationNumber(points, "m_007t"))
	setStationFloat(points, "m_090qc", makeupHeat, now)
	integrateStation(points, "m_091qc", makeupHeat, hours, now)
	setStationFloat(points, "m_056qc", netHeat*277777.8/12000, now)

	totalValveCommand := 0.0
	totalValveActual := 0.0
	for zone := 1; zone <= heatingStationZones; zone++ {
		z := strconv.Itoa(zone)
		totalValveCommand += stationNumber(points, "m_001opening_"+z)
		totalValveActual += stationNumber(points, "m_003opening_"+z)
	}
	setStationFloat(points, "m_005opening", totalValveCommand/heatingStationZones, now)
	setStationFloat(points, "m_007opening", totalValveActual/heatingStationZones, now)

	for pump := 1; pump <= 2; pump++ {
		p := strconv.Itoa(pump)
		maxFrequency := 0.0
		totalPower := 0.0
		for zone := 1; zone <= heatingStationZones; zone++ {
			z := strconv.Itoa(zone)
			maxFrequency = math.Max(maxFrequency, stationNumber(points, "m_007f_bs_"+z+"_"+p))
			totalPower += stationNumber(points, "m_007fpower_bs_"+z+"_"+p)
		}
		setStationFloat(points, "m_007f_bs_0_"+p, maxFrequency, now)
		setStationFloat(points, "m_007fpower_bs_0_"+p, totalPower, now)
	}

	totalPower := primaryPower + totalZonePower + 1.2
	setStationFloat(points, "m_001elecpower", totalPower, now)
	integrateStation(points, "m_002energyconsu", primaryPower, hours, now)
	for zone := 1; zone <= heatingStationZones; zone++ {
		id := fmt.Sprintf("m_002energuconsu_%d", zone)
		integrateStation(points, id, zonePowers[zone-1], hours, now)
	}
	makeupTotalPower := 0.0
	for zone := 1; zone <= heatingStationZones; zone++ {
		for pump := 1; pump <= heatingStationPumps; pump++ {
			makeupTotalPower += stationNumber(points, fmt.Sprintf("m_007fpower_bs_%d_%d", zone, pump))
		}
	}
	integrateStation(points, "m_002energyconsu_bs", makeupTotalPower, hours, now)
	integrateStation(points, "m_001elec", totalPower, hours, now)
	integrateStation(points, "m_002elec", totalPower*0.48, hours, now)

	waterLevel := approach(stationNumber(points, "m_001waterlevel"), 1.65+0.03*math.Sin(seconds/97), 120, dt)
	setStationFloat(points, "m_001waterlevel", waterLevel, now)
	setStationInt(points, "m_001sw", boolInt(waterLevel < 0.5 || waterLevel > 2.3), now)
	setStationInt(points, "m_001ss", 0, now)
	setStationFloat(points, "m_019qc", 0, now)
	setStationFloat(points, "m_021qc", netHeat, now)
	integrateStation(points, "m_020qc", 0, hours, now)
	integrateStation(points, "m_022qc", netHeat, hours, now)

	sourceShares := []struct {
		heat, total, flow, temp string
		share                   float64
		tempOffset              float64
	}{
		{"m_003qcbh", "m_006qcbh", "m_003qbh", "m_001tbh", 0.55, -1},
		{"m_003qcdb", "m_006qcdb", "m_003qdb", "m_001tdb", 0.30, -4},
		{"m_003qcdr", "m_006qcdr", "m_003qdr", "m_001tdr", 0.15, -2},
	}
	for _, source := range sourceShares {
		setStationFloat(points, source.heat, netHeat*source.share, now)
		integrateStation(points, source.total, netHeat*source.share, hours, now)
		if source.flow == "m_003qdr" {
			setStationFloat(points, source.flow, netHeat*source.share, now)
		} else {
			setStationFloat(points, source.flow, primaryFlow*source.share, now)
		}
		setStationFloat(points, source.temp, primarySupply+source.tempOffset, now)
	}
	setStationFloat(points, "m_002tdr", primaryReturn+1, now)
}

func (store *Store) applyStationCommandAliasesLocked(device *Device, pointID string, value any, now time.Time) {
	if device == nil || device.ID != heatingStationDeviceID {
		return
	}
	points := store.points[heatingStationDeviceID]
	if pointID == "m_plc_control_mode" {
		if number, err := toFloat(value); err == nil {
			if number >= 0.5 {
				device.Mode = "auto"
			} else {
				device.Mode = "manual"
			}
		}
		return
	}
	switch pointID {
	case "m_001f":
		for pump := 1; pump <= heatingStationPumps; pump++ {
			p := strconv.Itoa(pump)
			setStationValue(points, "m_001f_"+p, value, now)
			setStationInt(points, "m_003pump_controllable_"+p, 0, now)
		}
		return
	case "m_001opening":
		setStationValue(points, "m_002opening", value, now)
		setStationInt(points, "m_valve_controltype", 0, now)
		return
	case "m_002opening":
		setStationValue(points, "m_001opening", value, now)
		setStationInt(points, "m_valve_controltype", 0, now)
		return
	case "m_005opening":
		for zone := 1; zone <= heatingStationZones; zone++ {
			z := strconv.Itoa(zone)
			setStationValue(points, "m_001opening_"+z, value, now)
			setStationValue(points, "m_005opening_"+z, value, now)
			setStationInt(points, "m_valve_controltype_"+z, 0, now)
		}
		return
	}
	for zone := 1; zone <= heatingStationZones; zone++ {
		z := strconv.Itoa(zone)
		switch pointID {
		case "m_004sett_" + z:
			setStationValue(points, "m_026t_"+z, value, now)
		case "m_026t_" + z:
			setStationValue(points, "m_004sett_"+z, value, now)
		case "m_005opening_" + z:
			setStationValue(points, "m_001opening_"+z, value, now)
			setStationInt(points, "m_valve_controltype_"+z, 0, now)
		case "m_001opening_" + z:
			setStationValue(points, "m_005opening_"+z, value, now)
			setStationInt(points, "m_valve_controltype_"+z, 0, now)
		case "m_005f_" + z:
			setStationInt(points, "m_plc_control_mode_"+z, 0, now)
			for pump := 1; pump <= heatingStationPumps; pump++ {
				setStationValue(points, "m_005f_"+z+"_"+strconv.Itoa(pump), value, now)
			}
		case "m_adjust_value_" + z:
			number, _ := toFloat(value)
			delta := 0.5
			if number >= 0.5 {
				delta = -0.5
			}
			next := clamp(stationNumber(points, "m_026t_"+z)+delta, 20, 100)
			setStationFloat(points, "m_026t_"+z, next, now)
			setStationFloat(points, "m_004sett_"+z, next, now)
		}
		for valve := 1; valve <= 2; valve++ {
			v := strconv.Itoa(valve)
			if pointID == "m_001opening_"+z+"_"+v {
				setStationInt(points, "m_valve_controllable_"+z+"_"+v, 0, now)
			}
		}
		for pump := 1; pump <= heatingStationPumps; pump++ {
			p := strconv.Itoa(pump)
			if pointID == "m_005f_"+z+"_"+p {
				setStationInt(points, "m_plc_control_mode_"+z, 0, now)
			}
		}
	}
	for pump := 1; pump <= heatingStationPumps; pump++ {
		p := strconv.Itoa(pump)
		if pointID == "m_001f_"+p {
			setStationInt(points, "m_003pump_controllable_"+p, 0, now)
			return
		}
	}
}
func stationNumber(points map[string]*Point, id string) float64 {
	point := points[id]
	if point == nil {
		return 0
	}
	number, _ := toFloat(point.Value)
	return number
}

func stationInt(points map[string]*Point, id string) int64 {
	return int64(math.Round(stationNumber(points, id)))
}

func setStationFloat(points map[string]*Point, id string, value float64, now time.Time) {
	point := points[id]
	if point == nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	if point.Min != nil {
		value = math.Max(value, *point.Min)
	}
	if point.Max != nil {
		value = math.Min(value, *point.Max)
	}
	point.Value = math.Round(value*1000) / 1000
	point.UpdatedAt = now
}

func setStationInt(points map[string]*Point, id string, value int64, now time.Time) {
	point := points[id]
	if point == nil {
		return
	}
	point.Value = value
	point.UpdatedAt = now
}

func setStationValue(points map[string]*Point, id string, value any, now time.Time) {
	point := points[id]
	if point == nil {
		return
	}
	point.Value = value
	point.UpdatedAt = now
}

func integrateStation(points map[string]*Point, id string, rate, hours float64, now time.Time) {
	setStationFloat(points, id, stationNumber(points, id)+rate*hours, now)
}

func approach(current, target, timeConstant, dt float64) float64 {
	if timeConstant <= 0 {
		return target
	}
	alpha := 1 - math.Exp(-dt/timeConstant)
	return current + (target-current)*alpha
}

func stationZoneFromSuffix(pointID, prefix string) (int, bool) {
	if !strings.HasPrefix(pointID, prefix) {
		return 0, false
	}
	zone, err := strconv.Atoi(strings.TrimPrefix(pointID, prefix))
	return zone, err == nil && zone >= 1 && zone <= heatingStationZones
}

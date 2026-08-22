package main

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func TestHeatingStationFieldModelAndRelationships(t *testing.T) {
	store := newStore(defaultConfig())
	beforeTotal := mustStationNumber(t, store, "m_006qc")
	store.Tick(store.StartedAt().Add(time.Second))

	device, ok := store.DeviceSnapshot(heatingStationDeviceID)
	if !ok {
		t.Fatal("heating-station missing")
	}
	if len(device.Points) < 150 {
		t.Fatalf("point count=%d, want at least 150", len(device.Points))
	}
	for _, id := range []string{
		"pid", "aligntime", "m_001t", "m_003q", "m_003qc",
		"m_002t_1", "m_002t_2", "m_002t_3", "m_002t_4", "m_002t_5",
		"m_004t_1", "m_039qc_1", "m_001opening_1_1",
		"m_007f_2_3", "m_state_bs_2_3", "m_001elecpower",
	} {
		point := findStationPoint(device, id)
		if point == nil {
			t.Fatalf("required point %s missing", id)
		}
		if point.DatabaseType == "" || point.Category == "" {
			t.Fatalf("%s metadata incomplete: database_type=%q category=%q", id, point.DatabaseType, point.Category)
		}
		if point.Address["database"] != id {
			t.Fatalf("%s database address=%q", id, point.Address["database"])
		}
	}

	supplyTemperature := mustStationNumber(t, store, "m_001t")
	returnTemperature := mustStationNumber(t, store, "m_002t")
	deltaTemperature := mustStationNumber(t, store, "m_003t")
	assertNear(t, "m_003t", deltaTemperature, supplyTemperature-returnTemperature, 0.002)
	if findStationPoint(device, "m_002t_n") != nil {
		t.Fatal("placeholder point m_002t_n must not exist")
	}
	for index, id := range []string{"m_002t_1", "m_002t_2", "m_002t_3", "m_002t_4", "m_002t_5"} {
		point := findStationPoint(device, id)
		if point.Address["mqtt"] != "telemetry."+id {
			t.Fatalf("%s mqtt address=%q", id, point.Address["mqtt"])
		}
		expected := returnTemperature - (0.3 + float64(index)*0.2)
		assertNear(t, id, mustStationNumber(t, store, id), expected, 0.002)
	}

	supplyPressure := mustStationNumber(t, store, "m_001p")
	returnPressure := mustStationNumber(t, store, "m_002p")
	deltaPressure := mustStationNumber(t, store, "m_003p")
	assertNear(t, "m_003p", deltaPressure, (supplyPressure-returnPressure)*1000, 0.6)

	supplyEnthalpy := mustStationNumber(t, store, "m_001qc")
	returnEnthalpy := mustStationNumber(t, store, "m_002qc")
	netHeat := mustStationNumber(t, store, "m_003qc")
	assertNear(t, "m_003qc", netHeat, supplyEnthalpy-returnEnthalpy, 0.002)

	primarySupplyFlow := mustStationNumber(t, store, "m_001q")
	primaryFlow := mustStationNumber(t, store, "m_003q")
	assertNear(t, "m_003q", primaryFlow, primarySupplyFlow, 0.001)

	zoneFlow := mustStationNumber(t, store, "m_039q_1")
	zoneDelta := mustStationNumber(t, store, "m_008t_1")
	zoneHeat := mustStationNumber(t, store, "m_039qc_1")
	assertNear(t, "m_039qc_1", zoneHeat, waterHeatCoefficient*zoneFlow*zoneDelta, 0.003)

	afterTotal := mustStationNumber(t, store, "m_006qc")
	if afterTotal <= beforeTotal {
		t.Fatalf("m_006qc did not accumulate: before=%f after=%f", beforeTotal, afterTotal)
	}
	if power := mustStationNumber(t, store, "m_001elecpower"); power <= 0 {
		t.Fatalf("m_001elecpower=%f", power)
	}

	for _, id := range []string{"m_003t", "m_003p", "m_003qc", "m_039qc_1"} {
		point := findStationPoint(device, id)
		if point.Logic == "" || len(point.DependsOn) == 0 {
			t.Fatalf("%s relationship metadata missing: logic=%q depends_on=%v", id, point.Logic, point.DependsOn)
		}
	}
}

func TestHeatingStationControlAliasesAndModes(t *testing.T) {
	store := newStore(defaultConfig())
	if _, err := store.SetPoint(heatingStationDeviceID, "m_004sett_1", 62.0, "test", true); err != nil {
		t.Fatal(err)
	}
	if value := mustStationNumber(t, store, "m_026t_1"); value != 62 {
		t.Fatalf("m_026t_1 alias=%v", value)
	}

	if _, err := store.SetPoint(heatingStationDeviceID, "m_adjust_value_1", 0, "test", true); err != nil {
		t.Fatal(err)
	}
	if value := mustStationNumber(t, store, "m_026t_1"); value != 62.5 {
		t.Fatalf("up-adjusted m_026t_1=%v", value)
	}
	if _, err := store.SetPoint(heatingStationDeviceID, "m_adjust_value_1", 1, "test", true); err != nil {
		t.Fatal(err)
	}
	if value := mustStationNumber(t, store, "m_026t_1"); value != 62 {
		t.Fatalf("down-adjusted m_026t_1=%v", value)
	}

	manual := "manual"
	if err := store.SetDevice(heatingStationDeviceID, nil, manual, "", "test"); err != nil {
		t.Fatal(err)
	}
	if value := mustStationNumber(t, store, "m_plc_control_mode"); value != 0 {
		t.Fatalf("manual m_plc_control_mode=%v", value)
	}
	if _, err := store.SetPoint(heatingStationDeviceID, "m_plc_control_mode", 1, "test", true); err != nil {
		t.Fatal(err)
	}
	device, _ := store.DeviceSnapshot(heatingStationDeviceID)
	if device.Mode != "auto" {
		t.Fatalf("device mode=%s after PLC auto write", device.Mode)
	}
}

func TestHeatingStationValveAndPumpDynamics(t *testing.T) {
	store := newStore(defaultConfig())
	if err := store.SetDevice(heatingStationDeviceID, nil, "manual", "", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPoint(heatingStationDeviceID, "m_001opening_1", 20.0, "test", true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.SetPoint(heatingStationDeviceID, "m_005f_1_1", 25.0, "test", true); err != nil {
		t.Fatal(err)
	}
	beforeValve := mustStationNumber(t, store, "m_003opening_1")
	beforeFrequency := mustStationNumber(t, store, "m_007f_1_1")
	store.Tick(store.StartedAt().Add(2 * time.Second))
	afterValve := mustStationNumber(t, store, "m_003opening_1")
	afterFrequency := mustStationNumber(t, store, "m_007f_1_1")
	if !(afterValve < beforeValve && afterValve > 20) {
		t.Fatalf("valve lag invalid: before=%f after=%f target=20", beforeValve, afterValve)
	}
	if !(afterFrequency < beforeFrequency && afterFrequency > 25) {
		t.Fatalf("pump lag invalid: before=%f after=%f target=25", beforeFrequency, afterFrequency)
	}
}

func TestHeatingStationPrimaryPumpSetpointDrivesFlowAndPower(t *testing.T) {
	store := newStore(defaultConfig())
	at := store.StartedAt()
	advanceStore(t, store, &at, 20)

	if _, err := store.SetPoint(heatingStationDeviceID, "m_001f", 12.0, "test", true); err != nil {
		t.Fatal(err)
	}
	for pump := 1; pump <= heatingStationPumps; pump++ {
		command := mustStationNumber(t, store, fmt.Sprintf("m_001f_%d", pump))
		controllable := mustStationNumber(t, store, fmt.Sprintf("m_003pump_controllable_%d", pump))
		if command != 12 || controllable != 0 {
			t.Fatalf("primary pump %d command=%f controllable=%f", pump, command, controllable)
		}
	}
	advanceStore(t, store, &at, 25)
	lowFrequency := mustStationNumber(t, store, "m_003f")
	lowFlow := mustStationNumber(t, store, "m_003q")
	lowPower := mustStationNumber(t, store, "m_003fpower_1")
	if lowFrequency >= 15 || lowPower >= 0.5 {
		t.Fatalf("low primary pump response invalid: frequency=%f flow=%f power=%f", lowFrequency, lowFlow, lowPower)
	}

	if _, err := store.SetPoint(heatingStationDeviceID, "m_001f", 45.0, "test", true); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 25)
	highFrequency := mustStationNumber(t, store, "m_003f")
	highFlow := mustStationNumber(t, store, "m_003q")
	highPower := mustStationNumber(t, store, "m_003fpower_1")
	if highFrequency <= 42 || highFlow <= lowFlow*2.5 || highPower <= lowPower*20 {
		t.Fatalf("high primary pump response invalid: frequency=%f flow %f->%f power %f->%f", highFrequency, lowFlow, highFlow, lowPower, highPower)
	}
}

func TestHeatingStationZonePumpSetpointDrivesFlowAndPower(t *testing.T) {
	store := newStore(defaultConfig())
	at := store.StartedAt()
	advanceStore(t, store, &at, 20)
	if _, err := store.SetPoint(heatingStationDeviceID, "m_005f_1", 15.0, "test", true); err != nil {
		t.Fatal(err)
	}
	if mode := mustStationNumber(t, store, "m_plc_control_mode_1"); mode != 0 {
		t.Fatalf("zone pump write did not select manual mode: %v", mode)
	}
	for pump := 1; pump <= heatingStationPumps; pump++ {
		command := mustStationNumber(t, store, fmt.Sprintf("m_005f_1_%d", pump))
		if command != 15 {
			t.Fatalf("pump %d command=%f, want 15", pump, command)
		}
	}
	advanceStore(t, store, &at, 25)
	lowFrequency := mustStationNumber(t, store, "m_007f_1")
	lowFlow := mustStationNumber(t, store, "m_039q_1")
	lowPower := mustStationNumber(t, store, "m_001elecpower_1")
	if lowFrequency >= 18 || lowPower >= 3 {
		t.Fatalf("low pump frequency response invalid: frequency=%f flow=%f power=%f", lowFrequency, lowFlow, lowPower)
	}

	if _, err := store.SetPoint(heatingStationDeviceID, "m_005f_1", 45.0, "test", true); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 25)
	highFrequency := mustStationNumber(t, store, "m_007f_1")
	highFlow := mustStationNumber(t, store, "m_039q_1")
	highPower := mustStationNumber(t, store, "m_001elecpower_1")
	if highFrequency <= 42 || highFlow <= lowFlow*2 || highPower <= lowPower*8 {
		t.Fatalf("high pump frequency response invalid: frequency=%f flow %f->%f power %f->%f", highFrequency, lowFlow, highFlow, lowPower, highPower)
	}
}

func TestHeatingStationValveCommandsDriveHydraulicAndThermalResponse(t *testing.T) {
	store := newStore(defaultConfig())
	at := store.StartedAt()
	advanceStore(t, store, &at, 20)

	baselineZoneFlow := mustStationNumber(t, store, "m_039q_1")
	baselineZoneHeat := mustStationNumber(t, store, "m_039qc_1")
	if _, err := store.SetPoint(heatingStationDeviceID, "m_001opening_1", 0.0, "test", true); err != nil {
		t.Fatal(err)
	}
	if controlMode := mustStationNumber(t, store, "m_valve_controltype_1"); controlMode != 0 {
		t.Fatalf("zone valve write did not select manual valve loop: %v", controlMode)
	}
	advanceStore(t, store, &at, 35)
	closedValve := mustStationNumber(t, store, "m_003opening_1")
	closedZoneFlow := mustStationNumber(t, store, "m_039q_1")
	closedZoneHeat := mustStationNumber(t, store, "m_039qc_1")
	if closedValve >= 5 {
		t.Fatalf("zone valve did not close with actuator lag: actual=%f", closedValve)
	}
	if closedZoneFlow >= baselineZoneFlow*0.45 {
		t.Fatalf("zone flow did not fall after closing valve: baseline=%f closed=%f", baselineZoneFlow, closedZoneFlow)
	}
	if closedZoneHeat >= baselineZoneHeat*0.60 {
		t.Fatalf("zone heat did not fall after closing valve: baseline=%f closed=%f", baselineZoneHeat, closedZoneHeat)
	}

	if _, err := store.SetPoint(heatingStationDeviceID, "m_001opening_1", 95.0, "test", true); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 45)
	openValve := mustStationNumber(t, store, "m_003opening_1")
	openZoneFlow := mustStationNumber(t, store, "m_039q_1")
	openZoneHeat := mustStationNumber(t, store, "m_039qc_1")
	if openValve <= 90 {
		t.Fatalf("zone valve did not reopen with actuator lag: actual=%f", openValve)
	}
	if openZoneFlow <= closedZoneFlow+25 {
		t.Fatalf("zone flow did not recover after opening valve: closed=%f open=%f", closedZoneFlow, openZoneFlow)
	}
	if openZoneHeat <= closedZoneHeat+0.8 {
		t.Fatalf("zone heat did not recover after opening valve: closed=%f open=%f", closedZoneHeat, openZoneHeat)
	}

	baselinePrimaryFlow := mustStationNumber(t, store, "m_003q")
	if _, err := store.SetPoint(heatingStationDeviceID, "m_001opening", 0.0, "test", true); err != nil {
		t.Fatal(err)
	}
	if paired := mustStationNumber(t, store, "m_002opening"); paired != 0 {
		t.Fatalf("return valve command not paired with supply valve: %f", paired)
	}
	if controlMode := mustStationNumber(t, store, "m_valve_controltype"); controlMode != 0 {
		t.Fatalf("primary valve write did not select manual valve loop: %v", controlMode)
	}
	advanceStore(t, store, &at, 35)
	closedPrimaryFlow := mustStationNumber(t, store, "m_003q")
	if closedPrimaryFlow >= baselinePrimaryFlow*0.35 {
		t.Fatalf("primary flow did not fall after closing paired valves: baseline=%f closed=%f", baselinePrimaryFlow, closedPrimaryFlow)
	}

	if _, err := store.SetPoint(heatingStationDeviceID, "m_001opening", 95.0, "test", true); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 45)
	openPrimaryFlow := mustStationNumber(t, store, "m_003q")
	if openPrimaryFlow <= closedPrimaryFlow+25 {
		t.Fatalf("primary flow did not recover after opening paired valves: closed=%f open=%f", closedPrimaryFlow, openPrimaryFlow)
	}
}

func TestVirtualStationValvePumpAndHeatAreCoupled(t *testing.T) {
	store := newStore(defaultConfig())
	const deviceID = "virtual-station-02"
	device, ok := store.DeviceSnapshot(deviceID)
	if !ok {
		t.Fatal("virtual station missing")
	}
	if len(device.Points) != 16 {
		t.Fatalf("virtual station point count=%d, want 16 linked points", len(device.Points))
	}
	for _, id := range []string{
		"valve_setpoint", "valve_opening", "pump_frequency_setpoint", "pump_frequency",
		"pump_power", "return_pressure", "differential_pressure", "temperature_delta", "instant_heat",
	} {
		point := findStationPoint(device, id)
		if point == nil {
			t.Fatalf("linked virtual point %s missing", id)
		}
		if !point.Writable && id != "pump_power" && len(point.DependsOn) == 0 {
			t.Fatalf("linked virtual point %s has no dependency metadata", id)
		}
	}

	at := store.StartedAt()
	advanceStore(t, store, &at, 15)
	baselineFlow := mustDeviceNumber(t, store, deviceID, "instant_flow")
	baselineHeat := mustDeviceNumber(t, store, deviceID, "instant_heat")

	if _, err := store.SetPoint(deviceID, "valve_setpoint", 0.0, "test", true); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 35)
	closedValve := mustDeviceNumber(t, store, deviceID, "valve_opening")
	closedFlow := mustDeviceNumber(t, store, deviceID, "instant_flow")
	closedHeat := mustDeviceNumber(t, store, deviceID, "instant_heat")
	if closedValve >= 4 {
		t.Fatalf("virtual valve did not close: %f", closedValve)
	}
	if closedFlow >= baselineFlow*0.35 || closedHeat >= baselineHeat*0.50 {
		t.Fatalf("virtual valve response invalid: flow %f->%f heat %f->%f", baselineFlow, closedFlow, baselineHeat, closedHeat)
	}

	if _, err := store.SetPoint(deviceID, "valve_setpoint", 95.0, "test", true); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 45)
	openFlow := mustDeviceNumber(t, store, deviceID, "instant_flow")
	openHeat := mustDeviceNumber(t, store, deviceID, "instant_heat")
	if openFlow <= closedFlow+35 || openHeat <= closedHeat+0.8 {
		t.Fatalf("virtual valve reopen response invalid: flow %f->%f heat %f->%f", closedFlow, openFlow, closedHeat, openHeat)
	}

	supplyPressure := mustDeviceNumber(t, store, deviceID, "supply_pressure")
	returnPressure := mustDeviceNumber(t, store, deviceID, "return_pressure")
	deltaPressure := mustDeviceNumber(t, store, deviceID, "differential_pressure")
	assertNear(t, "virtual pressure relationship", (supplyPressure-returnPressure)*1000, deltaPressure, 1.2)
	flow := mustDeviceNumber(t, store, deviceID, "instant_flow")
	deltaTemperature := mustDeviceNumber(t, store, deviceID, "temperature_delta")
	heat := mustDeviceNumber(t, store, deviceID, "instant_heat")
	assertNear(t, "virtual heat relationship", heat, waterHeatCoefficient*flow*deltaTemperature, 0.01)

	if _, err := store.SetPoint(deviceID, "pump_running", false, "test", true); err != nil {
		t.Fatal(err)
	}
	runningFrequency := mustDeviceNumber(t, store, deviceID, "pump_frequency")
	advanceStore(t, store, &at, 35)
	stoppedFrequency := mustDeviceNumber(t, store, deviceID, "pump_frequency")
	stoppedFlow := mustDeviceNumber(t, store, deviceID, "instant_flow")
	stoppedPower := mustDeviceNumber(t, store, deviceID, "pump_power")
	if stoppedFrequency >= runningFrequency*0.10 || stoppedFlow >= openFlow*0.12 || stoppedPower != 0 {
		t.Fatalf("virtual pump stop response invalid: frequency %f->%f flow %f->%f power=%f", runningFrequency, stoppedFrequency, openFlow, stoppedFlow, stoppedPower)
	}

	if err := store.ApplyScenario("normal", "test"); err != nil {
		t.Fatal(err)
	}
	advanceStore(t, store, &at, 25)
	restartedFrequency := mustDeviceNumber(t, store, deviceID, "pump_frequency")
	restartedFlow := mustDeviceNumber(t, store, deviceID, "instant_flow")
	if restartedFrequency <= 30 || restartedFlow <= 35 {
		t.Fatalf("normal scenario did not restore virtual controls: frequency=%f flow=%f", restartedFrequency, restartedFlow)
	}
	device, _ = store.DeviceSnapshot(deviceID)
	pumpRunningPoint := findStationPoint(device, "pump_running")
	if pumpRunningPoint == nil || pumpRunningPoint.Value != true {
		t.Fatalf("normal scenario pump command=%v", pumpRunningPoint)
	}
}

func advanceStore(t *testing.T, store *Store, at *time.Time, seconds int) {
	t.Helper()
	for step := 0; step < seconds; step++ {
		*at = at.Add(time.Second)
		store.Tick(*at)
	}
}

func mustDeviceNumber(t *testing.T, store *Store, deviceID, pointID string) float64 {
	t.Helper()
	value, ok := store.PointValue(deviceID, pointID)
	if !ok {
		t.Fatalf("point %s.%s missing", deviceID, pointID)
	}
	number, err := toFloat(value)
	if err != nil {
		t.Fatalf("point %s.%s value=%v: %v", deviceID, pointID, value, err)
	}
	return number
}

func mustStationNumber(t *testing.T, store *Store, id string) float64 {
	t.Helper()
	value, ok := store.PointValue(heatingStationDeviceID, id)
	if !ok {
		t.Fatalf("point %s missing", id)
	}
	number, err := toFloat(value)
	if err != nil {
		t.Fatalf("point %s value=%v: %v", id, value, err)
	}
	return number
}

func findStationPoint(device *Device, id string) *Point {
	for _, point := range device.Points {
		if point.ID == id {
			return point
		}
	}
	return nil
}

func assertNear(t *testing.T, name string, actual, expected, tolerance float64) {
	t.Helper()
	if math.Abs(actual-expected) > tolerance {
		t.Fatalf("%s actual=%f expected=%f tolerance=%f", name, actual, expected, tolerance)
	}
}

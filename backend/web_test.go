package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	webTestUsername      = "web-test-admin"
	webTestPassword      = "web-test-password-2026"
	webTestSessionSecret = "web-test-session-secret-32-characters-minimum"
	webTestMQTTUsername  = "mqtt-test-user"
	webTestMQTTPassword  = "mqtt-test-password"
)

func newWebTestServer(t *testing.T) (*httptest.Server, *Store) {
	t.Helper()
	cfg := defaultConfig()
	cfg.Web.UsernameEnv = "IOT_SIM_WEB_TEST_USERNAME"
	cfg.Web.PasswordEnv = "IOT_SIM_WEB_TEST_PASSWORD"
	cfg.Web.SessionSecretEnv = "IOT_SIM_WEB_TEST_SESSION_SECRET"
	cfg.MQTT.UsernameEnv = "IOT_SIM_MQTT_TEST_USERNAME"
	cfg.MQTT.PasswordEnv = "IOT_SIM_MQTT_TEST_PASSWORD"
	t.Setenv(cfg.Web.UsernameEnv, webTestUsername)
	t.Setenv(cfg.Web.PasswordEnv, webTestPassword)
	t.Setenv(cfg.Web.SessionSecretEnv, webTestSessionSecret)
	t.Setenv(cfg.MQTT.UsernameEnv, webTestMQTTUsername)
	t.Setenv(cfg.MQTT.PasswordEnv, webTestMQTTPassword)
	store := newStore(cfg)
	api := &webAPI{cfg: cfg, store: store}
	server := httptest.NewServer(api.handler())
	t.Cleanup(server.Close)
	return server, store
}

func loginWebTestClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("create cookie jar: %v", err)
	}
	client := &http.Client{
		Jar: jar,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	response, err := client.PostForm(server.URL+"/login", url.Values{
		"username": {webTestUsername},
		"password": {webTestPassword},
	})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/" {
		t.Fatalf("login status=%d location=%q", response.StatusCode, response.Header.Get("Location"))
	}
	setCookie := response.Header.Get("Set-Cookie")
	for _, marker := range []string{webSessionCookieName + "=", "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(setCookie, marker) {
			t.Fatalf("login cookie missing %q: %s", marker, setCookie)
		}
	}
	client.CheckRedirect = nil
	return client
}

func requestJSON(t *testing.T, client *http.Client, method, requestURL string, payload any, expectedStatus int) map[string]any {
	t.Helper()
	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
		body = bytes.NewReader(encoded)
	}
	request, err := http.NewRequest(method, requestURL, body)
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("%s %s: %v", method, requestURL, err)
	}
	defer response.Body.Close()
	encoded, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if response.StatusCode != expectedStatus {
		t.Fatalf("%s %s status=%d want=%d body=%s", method, requestURL, response.StatusCode, expectedStatus, encoded)
	}
	if len(encoded) == 0 {
		return nil
	}
	var result map[string]any
	if err := json.Unmarshal(encoded, &result); err != nil {
		t.Fatalf("decode response %q: %v", encoded, err)
	}
	return result
}

func TestWebLoginRequiredAndMQTTCredentials(t *testing.T) {
	server, _ := newWebTestServer(t)
	noRedirect := &http.Client{CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := noRedirect.Get(server.URL + "/")
	if err != nil {
		t.Fatalf("GET protected page: %v", err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusSeeOther || response.Header.Get("Location") != "/login" {
		t.Fatalf("protected page status=%d location=%q", response.StatusCode, response.Header.Get("Location"))
	}
	unauthorized := requestJSON(t, noRedirect, http.MethodGet, server.URL+"/api/v1/health", nil, http.StatusUnauthorized)
	if unauthorized["error"] != "login_required" {
		t.Fatalf("unauthorized API response=%v", unauthorized)
	}
	loginPage, err := noRedirect.Get(server.URL + "/login")
	if err != nil {
		t.Fatalf("GET login: %v", err)
	}
	loginHTMLBytes, readErr := io.ReadAll(loginPage.Body)
	loginPage.Body.Close()
	if readErr != nil || loginPage.StatusCode != http.StatusOK {
		t.Fatalf("login page status=%d read=%v", loginPage.StatusCode, readErr)
	}
	for _, marker := range []string{"登录管理台", "登录账号", "登录密码", "安全会话", "具备物理联动", "toggle-login-password", "aria-pressed=\"false\""} {
		if !strings.Contains(string(loginHTMLBytes), marker) {
			t.Fatalf("login page missing %q", marker)
		}
	}
	wrongLogin, err := noRedirect.PostForm(server.URL+"/login", url.Values{"username": {webTestUsername}, "password": {"wrong-password"}})
	if err != nil {
		t.Fatalf("wrong login: %v", err)
	}
	wrongBody, _ := io.ReadAll(wrongLogin.Body)
	wrongLogin.Body.Close()
	if wrongLogin.StatusCode != http.StatusUnauthorized || !strings.Contains(string(wrongBody), "账号或密码错误") {
		t.Fatalf("wrong login status=%d body=%s", wrongLogin.StatusCode, wrongBody)
	}
	client := loginWebTestClient(t, server)
	credentials := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/mqtt-credentials", nil, http.StatusOK)
	if credentials["username"] != webTestMQTTUsername || credentials["password"] != webTestMQTTPassword {
		t.Fatalf("mqtt credentials response mismatch")
	}
	logoutRequest, _ := http.NewRequest(http.MethodPost, server.URL+"/logout", nil)
	logoutClient := *client
	logoutClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
	logoutResponse, err := logoutClient.Do(logoutRequest)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	logoutResponse.Body.Close()
	if logoutResponse.StatusCode != http.StatusSeeOther || logoutResponse.Header.Get("Location") != "/login" {
		t.Fatalf("logout status=%d location=%q", logoutResponse.StatusCode, logoutResponse.Header.Get("Location"))
	}
	requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/health", nil, http.StatusUnauthorized)
}

func TestDashboardLiteralDOMReferencesExist(t *testing.T) {
	ids := map[string]bool{}
	for _, match := range regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(dashboardHTML, -1) {
		ids[match[1]] = true
	}
	for _, match := range regexp.MustCompile(`getElementById\("([^"]+)"\)`).FindAllStringSubmatch(dashboardHTML, -1) {
		if !ids[match[1]] {
			t.Errorf("dashboard JavaScript references missing DOM id %q", match[1])
		}
	}
}

func TestWebDashboardAndRuntimeAPI(t *testing.T) {
	server, store := newWebTestServer(t)
	client := loginWebTestClient(t, server)

	response, err := client.Get(server.URL + "/")
	if err != nil {
		t.Fatalf("GET dashboard: %v", err)
	}
	dashboard, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatalf("read dashboard: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		t.Fatalf("dashboard status=%d", response.StatusCode)
	}
	for _, expected := range []string{
		"设备管理台",
		"设备管理",
		"协议管理",
		"设备点位",
		"设备事件",
		"10 台设备",
		"操作指南",
		"全局运行场景",
		"应用到全部设备",
		"物理联动仿真已启用",
		"simulation-callout",
		"查看联动规则",
		"观察物理联动",
		"阀门联动：",
		"m_003q_p",
		"新增模拟设备",
		"新增自定义设备点位",
		"device-search",
		"create-device-dialog",
		"device-settings-dialog",
		"create-point-dialog",
		"point-dialog-title",
		"编辑设备点位",
		"edit-point",
		"delete-point",
		"Modbus 数据区",
		"point-modbus-area",
		"point-modbus-offset",
		"point-modbus-scale",
		"逻辑地址：",
		"功能码：",
		"point-address-s7",
		"point-address-opcua",
		"point-address-mqtt",
		"point-address-http",
		"method: editingPointID ? \"PUT\" : \"POST\"",
		"method: \"DELETE\"",
		"window.confirm",
		"mutationRequest",
		"refreshToken",
		".operation-dialog[open]",
		"本地持久化",
		"退出登录",
		"登录会话",
		"/api/v1/devices",
		"font-size: 14px;",
		"#061a33",
	} {
		if !strings.Contains(string(dashboard), expected) {
			t.Fatalf("dashboard missing %q", expected)
		}
	}
	for _, unexpected := range []string{
		"协议连接配置",
		"完整点位地址映射",
		"HTTP / REST 调试控制台",
		"协议运行事件",
		"device-config-form",
		"create-point-address-protocol",
		"create-point-address-value",
		"API Token",
		"X-API-Token",
	} {
		if strings.Contains(string(dashboard), unexpected) {
			t.Fatalf("dashboard unexpectedly contains protocol content %q", unexpected)
		}
	}

	protocolResponse, err := client.Get(server.URL + "/protocols")
	if err != nil {
		t.Fatalf("GET protocols: %v", err)
	}
	protocolPage, readErr := io.ReadAll(protocolResponse.Body)
	protocolResponse.Body.Close()
	if readErr != nil {
		t.Fatalf("read protocols: %v", readErr)
	}
	if protocolResponse.StatusCode != http.StatusOK {
		t.Fatalf("protocols status=%d", protocolResponse.StatusCode)
	}
	protocolHTML := string(protocolPage)
	for _, expected := range []string{
		"协议管理台",
		"协议入口总览",
		"Modbus TCP",
		"Siemens S7",
		"OPC UA",
		"IEC 61850",
		"MQTT",
		"HTTP / REST",
		"href=\"/protocols/modbus\"",
		"href=\"/protocols/s7\"",
		"href=\"/protocols/opcua\"",
		"href=\"/protocols/iec61850\"",
		"href=\"/protocols/mqtt\"",
		"href=\"/protocols/http\"",
		"6 个独立工作台",
		"protocol-status",
		"配置状态",
		"读取失败",
		"退出登录",
		"#061a33",
	} {
		if !strings.Contains(protocolHTML, expected) {
			t.Fatalf("protocol overview missing %q", expected)
		}
	}
	for _, unexpected := range []string{
		"协议连接配置",
		"协议运行事件",
		"完整点位地址映射",
		"HTTP / REST 调试控制台",
		"应用设备配置",
	} {
		if strings.Contains(protocolHTML, unexpected) {
			t.Fatalf("protocol overview unexpectedly contains detail content %q", unexpected)
		}
	}

	detailRoutes := []struct {
		path   string
		marker string
	}{
		{path: "/protocols/modbus", marker: "数据区与功能码"},
		{path: "/protocols/s7", marker: "DB1 内存布局"},
		{path: "/protocols/opcua", marker: "节点模型说明"},
		{path: "/protocols/iec61850", marker: "IED 数据模型与读取示例"},
		{path: "/protocols/mqtt", marker: "MQTT Topic 与消息调试"},
		{path: "/protocols/http", marker: "HTTP API 测试工作台"},
	}
	for _, detail := range detailRoutes {
		detailResponse, detailErr := client.Get(server.URL + detail.path)
		if detailErr != nil {
			t.Fatalf("GET %s: %v", detail.path, detailErr)
		}
		detailPage, detailReadErr := io.ReadAll(detailResponse.Body)
		detailResponse.Body.Close()
		if detailReadErr != nil {
			t.Fatalf("read %s: %v", detail.path, detailReadErr)
		}
		if detailResponse.StatusCode != http.StatusOK {
			t.Fatalf("%s status=%d", detail.path, detailResponse.StatusCode)
		}
		for _, expected := range []string{"协议工作台", detail.marker, "font-size: 15px;", "#061a33", "Discrete Input · FC02", "数据区", "逻辑地址", "缩放", "功能码", "DB", "区域", "字节 / 位偏移", "NodeId", "ObjectReference", "FC", "Topic / 字段", "方向", "字段路径", "访问", "headersForProtocol()].concat(rows.map(rowValues))", "导出 CSV", "device.id + \"-\" + protocolKey + \"-points.csv\"", "遥测 Topic", "命令 Topic", "QoS 0 · Retain false", "单点 · point/value", "批量 · values", "mosquitto_sub", "mosquitto_pub", "telemetry.aligntime", "telemetry.m_002t_1", "telemetry.m_002t_5", "$MQTT_USERNAME", "HTTP API 测试工作台", "API 测试用例", "运行只读检查", "/api/v1/state?events=10", "path: \"/api/v1/devices/heating-station\"", "path: \"/api/v1/devices/heating-station/points/m_026t_1\"", "HTTP 批量控制", "network-fault", "测试通过", "MQTT 账号与密码", "账号（Username）", "密码（Password）", "账号与密码已显示", "登录后直接显示", "此凭据仅用于 MQTT Broker", "/api/v1/mqtt-credentials", "mqtt-username", "mqtt-password", "$IOT_SIM_WEB_USERNAME", "登录会话已生效", "iot-simulator.cookies", "退出登录", "copy-protocol-endpoint", "connection-copy", "每个参数均可一键复制", "aria-current", "请求历史", "高影响", "HTTP 遥测将暂时返回 503", "protocol-device-select", "mapping-count", "fetchJSON(\"/api/v1/devices\")", "encodeURIComponent(deviceID)", "localStorage.getItem(rememberedDeviceKey)", "当前设备没有可用的协议点位", "仅地址映射元数据；原始协议未暴露", "未暴露，不生成客户端连接或写入命令", "HTTP 设备 REST", "请求路径跟随当前设备", "设备点位资源", "replaceDeviceOptions", "}, 2000);", "}, 5000);"} {
			if !strings.Contains(string(detailPage), expected) {
				t.Fatalf("%s missing %q", detail.path, expected)
			}
		}
		for _, unexpected := range []string{"X-API-Token", "IOT_SIM_API_TOKEN", "http-token", "http-use-token", "密码默认掩码显示", "const headers = [\"点位标识\""} {
			if strings.Contains(string(detailPage), unexpected) {
				t.Fatalf("%s unexpectedly contains legacy auth %q", detail.path, unexpected)
			}
		}
	}

	unknownProtocolResponse, unknownProtocolErr := client.Get(server.URL + "/protocols/unknown")
	if unknownProtocolErr != nil {
		t.Fatalf("GET unknown protocol: %v", unknownProtocolErr)
	}
	unknownProtocolResponse.Body.Close()
	if unknownProtocolResponse.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown protocol status=%d", unknownProtocolResponse.StatusCode)
	}

	state := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/state?events=10", nil, http.StatusOK)
	devices, ok := state["devices"].([]any)
	if !ok || len(devices) != 10 {
		t.Fatalf("device count=%d type=%T", len(devices), state["devices"])
	}
	deviceJSON := devices[0].(map[string]any)
	if deviceJSON["id"] != heatingStationDeviceID {
		t.Fatalf("device id=%v", deviceJSON["id"])
	}

	health := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/health", nil, http.StatusOK)
	if health["ok"] != true || health["name"] != "iot-device-simulator" || health["devices_total"] != float64(10) {
		t.Fatalf("unexpected health response: %v", health)
	}

	runtimeConfig := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/config", nil, http.StatusOK)
	webConfig, ok := runtimeConfig["web"].(map[string]any)
	if !ok || webConfig["login_required"] != true || webConfig["session_hours"] != float64(8) {
		t.Fatalf("config web=%v", runtimeConfig["web"])
	}
	if _, legacy := webConfig["token_required"]; legacy {
		t.Fatalf("config web still exposes token auth: %v", webConfig)
	}
	if _, ok := runtimeConfig["mqtt"].(map[string]any); !ok {
		t.Fatalf("config mqtt=%T", runtimeConfig["mqtt"])
	}
	if _, ok := runtimeConfig["iec61850"].(map[string]any); !ok {
		t.Fatalf("config iec61850=%T", runtimeConfig["iec61850"])
	}
	if runtimeConfig["public_host"] == "" {
		t.Fatalf("config public_host=%v", runtimeConfig["public_host"])
	}
	storage, ok := runtimeConfig["storage"].(map[string]any)
	if !ok || storage["type"] != "sqlite" || storage["enabled"] != false {
		t.Fatalf("config storage=%v", runtimeConfig["storage"])
	}
	if _, exposed := runtimeConfig["database_file"]; exposed {
		t.Fatal("config API exposed database_file")
	}

	deviceAPI := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/devices/"+heatingStationDeviceID, nil, http.StatusOK)
	devicePoints, ok := deviceAPI["points"].([]any)
	if deviceAPI["id"] != heatingStationDeviceID || !ok || len(devicePoints) == 0 {
		t.Fatalf("unexpected device response: id=%v points=%T/%d", deviceAPI["id"], deviceAPI["points"], len(devicePoints))
	}

	scenarioCatalog := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/scenarios", nil, http.StatusOK)
	scenarioItems, ok := scenarioCatalog["scenarios"].([]any)
	if !ok {
		t.Fatalf("scenario catalog=%T", scenarioCatalog["scenarios"])
	}
	scenarioIDs := map[string]bool{}
	for _, item := range scenarioItems {
		scenario, valid := item.(map[string]any)
		if valid {
			scenarioID, hasID := scenario["id"].(string)
			if hasID {
				scenarioIDs[scenarioID] = true
			}
		}
	}
	if !scenarioIDs["normal"] || !scenarioIDs["network-fault"] {
		t.Fatalf("scenario ids=%v", scenarioIDs)
	}

	deviceCollection := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/devices", nil, http.StatusOK)
	collectionDevices, ok := deviceCollection["devices"].([]any)
	if !ok || len(collectionDevices) != 10 {
		t.Fatalf("device collection=%T/%d", deviceCollection["devices"], len(collectionDevices))
	}
	virtualFound := false
	for _, item := range collectionDevices {
		candidate, valid := item.(map[string]any)
		if valid && candidate["id"] == "virtual-station-10" {
			virtualFound = true
			break
		}
	}
	if !virtualFound {
		t.Fatal("virtual-station-10 missing from default devices")
	}
	virtualDevice := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/devices/virtual-station-10", nil, http.StatusOK)
	virtualPoints, ok := virtualDevice["points"].([]any)
	if !ok || len(virtualPoints) != 16 {
		t.Fatalf("virtual-station-10 points=%T/%d, want 16", virtualDevice["points"], len(virtualPoints))
	}
	virtualPointIDs := map[string]bool{}
	for _, item := range virtualPoints {
		point, valid := item.(map[string]any)
		if valid {
			pointID, _ := point["id"].(string)
			virtualPointIDs[pointID] = true
		}
	}
	for _, pointID := range []string{"valve_setpoint", "valve_opening", "pump_running", "pump_frequency_setpoint", "pump_frequency", "pump_power", "differential_pressure", "instant_flow", "instant_heat"} {
		if !virtualPointIDs[pointID] {
			t.Fatalf("virtual-station-10 missing linked point %s", pointID)
		}
	}

	createdDevice := requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/devices", map[string]any{
		"id":          "custom-boiler-11",
		"name":        "自定义锅炉房",
		"protocol":    "modbus",
		"description": "通过操作弹窗创建",
		"endpoint":    "tcp://192.0.2.10:1502",
		"enabled":     true,
	}, http.StatusCreated)
	createdDeviceBody, ok := createdDevice["device"].(map[string]any)
	if !ok || createdDeviceBody["id"] != "custom-boiler-11" || createdDeviceBody["mode"] != "auto" || createdDeviceBody["endpoint"] != "tcp://192.0.2.10:1502" {
		t.Fatalf("unexpected created device: %v", createdDevice)
	}
	createdEndpoints, ok := createdDeviceBody["endpoints"].(map[string]any)
	if !ok || createdEndpoints["modbus"] != "tcp://192.0.2.10:1502" || createdEndpoints["http"] != "http://127.0.0.1:18082/api/v1/devices/custom-boiler-11" {
		t.Fatalf("unexpected created device endpoints: %v", createdDeviceBody["endpoints"])
	}
	emptyDevice := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/devices/custom-boiler-11", nil, http.StatusOK)
	emptyPoints, ok := emptyDevice["points"].([]any)
	if !ok || len(emptyPoints) != 0 {
		t.Fatalf("empty device points=%T/%d", emptyDevice["points"], len(emptyPoints))
	}
	createdPoint := requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/devices/custom-boiler-11/points", map[string]any{
		"id":       "custom_supply_temperature",
		"name":     "自定义供温",
		"category": "自定义",
		"type":     "float",
		"unit":     "℃",
		"value":    42.5,
		"writable": true,
		"auto":     true,
		"min":      0,
		"max":      100,
		"address": map[string]string{
			"modbus": "40017 / HR16 ×0.1",
			"s7":     "DB1.DBD84 / REAL",
			"opcua":  "ns=2;s=custom-boiler-11.custom_supply_temperature",
			"mqtt":   "telemetry.custom-boiler-11.custom_supply_temperature / command.custom-boiler-11.custom_supply_temperature",
			"http":   "telemetry.custom_supply_temperature / control.custom_supply_temperature",
		},
		"remark": "弹窗创建的自定义点位",
	}, http.StatusCreated)
	createdPointBody, ok := createdPoint["point"].(map[string]any)
	if !ok || createdPointBody["id"] != "custom_supply_temperature" || createdPointBody["database_type"] != "numeric" {
		t.Fatalf("unexpected created point: %v", createdPoint)
	}
	createdAddress, ok := createdPointBody["address"].(map[string]any)
	if !ok || createdAddress["database"] != "custom_supply_temperature" || createdAddress["modbus"] != "40017 / HR16 ×0.1" || createdAddress["s7"] != "DB1.DBD84 / REAL" || createdAddress["opcua"] == "" || createdAddress["mqtt"] == "" || createdAddress["http"] == "" {
		t.Fatalf("unexpected created point address: %v", createdPointBody["address"])
	}
	writtenCustomPoint := requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/devices/custom-boiler-11/points/custom_supply_temperature", map[string]any{
		"value": 44,
	}, http.StatusOK)
	if writtenCustomPoint["value"] != float64(44) {
		t.Fatalf("custom point write=%v", writtenCustomPoint)
	}
	requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/devices/custom-boiler-11/points", map[string]any{
		"id": "custom_supply_temperature", "name": "重复点位", "type": "float", "value": 1,
	}, http.StatusConflict)
	editedPoint := requestJSON(t, client, http.MethodPut, server.URL+"/api/v1/devices/custom-boiler-11/points/custom_supply_temperature", map[string]any{
		"id":            "custom_supply_temperature",
		"name":          "自定义供温开关",
		"category":      "自定义",
		"database_type": "boolean",
		"type":          "boolean",
		"value":         true,
		"writable":      true,
		"auto":          false,
		"min":           nil,
		"max":           nil,
		"address": map[string]string{
			"database": "custom_supply_temperature",
			"modbus":   "00008 / COIL7",
			"s7":       "DB1.DBX64.7 / BOOL",
			"opcua":    "ns=2;s=custom-boiler-11.custom_supply_temperature",
			"mqtt":     "telemetry.custom-boiler-11.custom_supply_temperature / command.custom-boiler-11.custom_supply_temperature",
			"http":     "telemetry.custom_supply_temperature / control.custom_supply_temperature",
		},
		"remark": "弹窗编辑的自定义点位",
	}, http.StatusOK)
	editedPointBody, ok := editedPoint["point"].(map[string]any)
	if !ok || editedPointBody["name"] != "自定义供温开关" || editedPointBody["type"] != "boolean" || editedPointBody["custom"] != true {
		t.Fatalf("unexpected edited point: %v", editedPoint)
	}
	if _, exists := editedPointBody["min"]; exists {
		t.Fatalf("edited boolean point retained min: %v", editedPointBody)
	}
	editedAddress, ok := editedPointBody["address"].(map[string]any)
	if !ok || editedAddress["database"] != "custom_supply_temperature" || editedAddress["modbus"] != "00008 / COIL7" || editedAddress["s7"] != "DB1.DBX64.7 / BOOL" || editedAddress["opcua"] == "" || editedAddress["mqtt"] == "" || editedAddress["http"] == "" {
		t.Fatalf("unexpected edited point address: %v", editedPointBody["address"])
	}
	requestJSON(t, client, http.MethodDelete, server.URL+"/api/v1/devices/custom-boiler-11/points/custom_supply_temperature", nil, http.StatusOK)
	deletedPointDevice := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/devices/custom-boiler-11", nil, http.StatusOK)
	remainingPoints, ok := deletedPointDevice["points"].([]any)
	if !ok || len(remainingPoints) != 0 {
		t.Fatalf("custom point was not deleted: %v", deletedPointDevice["points"])
	}
	requestJSON(t, client, http.MethodDelete, server.URL+"/api/v1/devices/"+heatingStationDeviceID+"/points/m_026t_1", nil, http.StatusBadRequest)
	if snapshot := store.Snapshot(0); len(snapshot.Devices) != 11 {
		t.Fatalf("device count after custom create=%d", len(snapshot.Devices))
	}

	requestJSON(t, client, http.MethodPatch, server.URL+"/api/v1/devices/"+heatingStationDeviceID, map[string]any{
		"enabled": true,
		"mode":    "manual",
		"fault":   "stale",
	}, http.StatusOK)
	device, _ := store.DeviceSnapshot(heatingStationDeviceID)
	if device.Mode != "manual" || device.Fault != "stale" {
		t.Fatalf("device mode=%s fault=%s", device.Mode, device.Fault)
	}
	plcMode, _ := store.PointValue(heatingStationDeviceID, "m_plc_control_mode")
	if plcMode != int64(0) {
		t.Fatalf("m_plc_control_mode=%v", plcMode)
	}

	point := requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/devices/"+heatingStationDeviceID+"/points/m_026t_1", map[string]any{
		"value": 61,
	}, http.StatusOK)
	if point["value"] != float64(61) {
		t.Fatalf("m_026t_1 response=%v", point)
	}
	alias, _ := store.PointValue(heatingStationDeviceID, "m_004sett_1")
	if alias != float64(61) {
		t.Fatalf("m_004sett_1 alias=%v", alias)
	}

	requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/http-device/control", map[string]any{
		"point": "m_001opening_p",
		"value": 15,
	}, http.StatusOK)
	batchControl := requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/http-device/control", map[string]any{
		"values": map[string]any{
			"m_026t_1": 58,
			"m_027p_1": 180,
		},
	}, http.StatusOK)
	applied, ok := batchControl["applied"].(map[string]any)
	if !ok || applied["m_026t_1"] != float64(58) || applied["m_027p_1"] != float64(180) {
		t.Fatalf("unexpected batch control response: %v", batchControl)
	}

	telemetry := requestJSON(t, client, http.MethodGet, server.URL+"/api/v1/http-device/telemetry", nil, http.StatusOK)
	values := telemetry["telemetry"].(map[string]any)
	if values["m_001opening_p"] != float64(15) {
		t.Fatalf("m_001opening_p telemetry=%v", values["m_001opening_p"])
	}

	requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/scenarios", map[string]any{
		"name": "network-fault",
	}, http.StatusOK)
	faulted := store.Snapshot(0)
	if len(faulted.Devices) != 11 {
		t.Fatalf("fault scenario device count=%d", len(faulted.Devices))
	}
	for _, faultedDevice := range faulted.Devices {
		if faultedDevice.Fault != "offline" {
			t.Fatalf("%s fault=%s", faultedDevice.ID, faultedDevice.Fault)
		}
		for _, devicePoint := range faultedDevice.Points {
			if devicePoint.Quality != "bad" {
				t.Fatalf("%s.%s quality=%s", faultedDevice.ID, devicePoint.ID, devicePoint.Quality)
			}
		}
	}

	requestJSON(t, client, http.MethodPost, server.URL+"/api/v1/scenarios", map[string]any{
		"name": "normal",
	}, http.StatusOK)
	normal := store.Snapshot(0)
	for _, normalDevice := range normal.Devices {
		if !normalDevice.Enabled || normalDevice.Mode != "auto" || normalDevice.Fault != "none" {
			t.Fatalf("%s not restored: enabled=%t mode=%s fault=%s", normalDevice.ID, normalDevice.Enabled, normalDevice.Mode, normalDevice.Fault)
		}
		for _, devicePoint := range normalDevice.Points {
			if devicePoint.Quality != "good" {
				t.Fatalf("%s.%s quality=%s", normalDevice.ID, devicePoint.ID, devicePoint.Quality)
			}
		}
	}
}

func TestWebPersistenceFailuresReturnServerError(t *testing.T) {
	cfg := defaultConfig()
	cfg.DatabaseFile = filepath.Join(t.TempDir(), "simulator.db")
	store := openSQLiteTestStore(t, cfg)
	if err := store.db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
	api := &webAPI{cfg: cfg, store: store}

	pointRequest := httptest.NewRequest(http.MethodPost, "/api/v1/devices/heating-station/points/m_026t_1", strings.NewReader(`{"value":61}`))
	pointRequest.Header.Set("Content-Type", "application/json")
	pointResponse := httptest.NewRecorder()
	api.handlePoint(pointResponse, pointRequest, heatingStationDeviceID, "m_026t_1")
	if pointResponse.Code != http.StatusInternalServerError {
		t.Fatalf("point persistence status=%d body=%s", pointResponse.Code, pointResponse.Body.String())
	}

	controlRequest := httptest.NewRequest(http.MethodPost, "/api/v1/http-device/control", strings.NewReader(`{"point":"m_026t_1","value":62}`))
	controlRequest.Header.Set("Content-Type", "application/json")
	controlResponse := httptest.NewRecorder()
	api.handleHTTPDeviceControl(controlResponse, controlRequest)
	if controlResponse.Code != http.StatusInternalServerError || !strings.Contains(controlResponse.Body.String(), `"error":"persistence_failed"`) {
		t.Fatalf("control persistence status=%d body=%s", controlResponse.Code, controlResponse.Body.String())
	}
}

func TestDeviceUpdateValidationIsAtomic(t *testing.T) {
	store := newStore(defaultConfig())
	disabled := false
	err := store.SetDevice(heatingStationDeviceID, &disabled, "invalid", "offline", "test")
	if err == nil {
		t.Fatal("expected invalid mode error")
	}
	device, _ := store.DeviceSnapshot(heatingStationDeviceID)
	if !device.Enabled || device.Mode != "auto" || device.Fault != "none" {
		t.Fatalf("invalid update mutated device: enabled=%t mode=%s fault=%s", device.Enabled, device.Mode, device.Fault)
	}
}

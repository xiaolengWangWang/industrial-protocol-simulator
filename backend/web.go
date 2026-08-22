package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed dashboard.html
var dashboardHTML string

//go:embed protocols.html
var protocolsHTML string

//go:embed protocol_detail.html
var protocolDetailHTML string

//go:embed login.html
var loginHTML string

const (
	webSessionCookieName = "iot_sim_session"
	webSessionTTL        = 8 * time.Hour
)

type webService struct {
	server    *http.Server
	listener  net.Listener
	cancel    context.CancelFunc
	closeOnce sync.Once
}

type webAPI struct {
	cfg   Config
	store *Store
}

type deviceUpdateRequest struct {
	Enabled *bool
	Mode    *string
	Fault   *string
}

type deviceCreateRequest struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Protocol    string            `json:"protocol"`
	Description string            `json:"description"`
	Endpoint    string            `json:"endpoint"`
	Endpoints   map[string]string `json:"endpoints"`
	Enabled     *bool             `json:"enabled"`
}

type pointCreateRequest struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Category     string            `json:"category"`
	DatabaseType string            `json:"database_type"`
	Type         string            `json:"type"`
	Unit         string            `json:"unit"`
	Value        any               `json:"value"`
	Writable     bool              `json:"writable"`
	Auto         bool              `json:"auto"`
	Address      map[string]string `json:"address"`
	Min          *float64          `json:"min"`
	Max          *float64          `json:"max"`
	Remark       string            `json:"remark"`
	Logic        string            `json:"logic"`
	DependsOn    []string          `json:"depends_on"`
}

type pointUpdateRequest struct {
	ID           *string            `json:"id"`
	Name         *string            `json:"name"`
	Category     *string            `json:"category"`
	DatabaseType *string            `json:"database_type"`
	Type         *string            `json:"type"`
	Unit         *string            `json:"unit"`
	Value        json.RawMessage    `json:"value"`
	Writable     *bool              `json:"writable"`
	Auto         *bool              `json:"auto"`
	Address      *map[string]string `json:"address"`
	Min          json.RawMessage    `json:"min"`
	Max          json.RawMessage    `json:"max"`
	Remark       *string            `json:"remark"`
	Logic        *string            `json:"logic"`
	DependsOn    *[]string          `json:"depends_on"`
	Quality      *string            `json:"quality"`
	Custom       *bool              `json:"custom"`
	UpdatedAt    *time.Time         `json:"updated_at"`
}

func (input pointUpdateRequest) hasDefinitionFields() bool {
	return input.Name != nil || input.Category != nil || input.DatabaseType != nil || input.Type != nil || input.Unit != nil ||
		input.Writable != nil || input.Auto != nil || input.Address != nil || input.Min != nil || input.Max != nil ||
		input.Remark != nil || input.Logic != nil || input.DependsOn != nil
}

func decodePointValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New("缺少 value")
	}
	var value any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func decodePointBound(raw json.RawMessage) (*float64, error) {
	if string(raw) == "null" {
		return nil, nil
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, errors.New("min 和 max 必须是数字或 null")
	}
	return &value, nil
}

func (input pointUpdateRequest) apply(point *Point) error {
	if input.ID != nil && strings.TrimSpace(*input.ID) != point.ID {
		return errors.New("point id must match request path")
	}
	if input.Name != nil {
		point.Name = *input.Name
	}
	if input.Category != nil {
		point.Category = *input.Category
	}
	if input.DatabaseType != nil {
		point.DatabaseType = *input.DatabaseType
	}
	if input.Type != nil {
		point.Type = *input.Type
	}
	if input.Unit != nil {
		point.Unit = *input.Unit
	}
	if len(input.Value) > 0 {
		value, err := decodePointValue(input.Value)
		if err != nil {
			return err
		}
		point.Value = value
	}
	if input.Writable != nil {
		point.Writable = *input.Writable
	}
	if input.Auto != nil {
		point.Auto = *input.Auto
	}
	if input.Address != nil {
		point.Address = *input.Address
	}
	if input.Min != nil {
		value, err := decodePointBound(input.Min)
		if err != nil {
			return err
		}
		point.Min = value
	}
	if input.Max != nil {
		value, err := decodePointBound(input.Max)
		if err != nil {
			return err
		}
		point.Max = value
	}
	if input.Remark != nil {
		point.Remark = *input.Remark
	}
	if input.Logic != nil {
		point.Logic = *input.Logic
	}
	if input.DependsOn != nil {
		point.DependsOn = *input.DependsOn
	}
	return nil
}

func parseHTTPPointAddress(address, fallback string) (telemetry, control string) {
	telemetry, control = fallback, fallback
	for _, field := range strings.Split(address, "/") {
		field = strings.TrimSpace(field)
		if alias, ok := strings.CutPrefix(field, "telemetry."); ok && strings.TrimSpace(alias) != "" {
			telemetry = strings.TrimSpace(alias)
		}
		if alias, ok := strings.CutPrefix(field, "control."); ok && strings.TrimSpace(alias) != "" {
			control = strings.TrimSpace(alias)
		}
	}
	return telemetry, control
}

func httpControlPointIDs(points []*Point) map[string]string {
	aliases := make(map[string]string, len(points)*2)
	for _, point := range points {
		aliases[point.ID] = point.ID
	}
	for _, point := range points {
		_, alias := parseHTTPPointAddress(point.Address["http"], point.ID)
		if _, exists := aliases[alias]; !exists {
			aliases[alias] = point.ID
		}
	}
	return aliases
}

type scenarioRequest struct {
	Name string
}

func startWebServer(parent context.Context, cfg Config, store *Store) (*webService, error) {
	api := &webAPI{cfg: cfg, store: store}
	if err := api.validateLoginEnvironment(); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", cfg.Web.Listen)
	if err != nil {
		return nil, fmt.Errorf("listen web %s: %w", cfg.Web.Listen, err)
	}

	ctx, cancel := context.WithCancel(parent)
	server := &http.Server{
		Handler:           api.handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	service := &webService{server: server, listener: listener, cancel: cancel}

	go func() {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			store.AddEvent("error", "web_server", "", "", "web", serveErr.Error())
			log.Printf("Web 服务异常: %v", serveErr)
		}
	}()
	go func() {
		<-ctx.Done()
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	store.AddEvent("info", "protocol", "", "", "web", "Web 调试台已启动")
	log.Printf("Web 调试台监听 http://%s", listener.Addr())
	return service, nil
}

func (api *webAPI) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/login", api.handleLogin)
	mux.HandleFunc("/logout", api.handleLogout)
	mux.HandleFunc("/api/v1/mqtt-credentials", api.handleMQTTCredentials)
	mux.HandleFunc("/api/v1/health", api.handleHealth)
	mux.HandleFunc("/api/v1/state", api.handleState)
	mux.HandleFunc("/api/v1/config", api.handleConfig)
	mux.HandleFunc("/api/v1/devices", api.handleDeviceCollection)
	mux.HandleFunc("/api/v1/devices/", api.handleDevices)
	mux.HandleFunc("/api/v1/scenarios", api.handleScenarios)
	mux.HandleFunc("/api/v1/http-device/telemetry", api.handleHTTPDeviceTelemetry)
	mux.HandleFunc("/api/v1/http-device/control", api.handleHTTPDeviceControl)
	mux.HandleFunc("/", api.handleRoot)
	return api.middleware(mux)
}

func (service *webService) Close() error {
	var result error
	service.closeOnce.Do(func() {
		service.cancel()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		result = service.server.Shutdown(ctx)
		if errors.Is(result, http.ErrServerClosed) {
			result = nil
		}
	})
	return result
}

func (api *webAPI) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("X-Frame-Options", "DENY")
		writer.Header().Set("Referrer-Policy", "no-referrer")
		writer.Header().Set("Cache-Control", "no-store")
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("Web 请求 panic: %v", recovered)
				writeAPIError(writer, http.StatusInternalServerError, "internal_error", "服务内部错误")
			}
		}()
		if request.URL.Path == "/login" {
			next.ServeHTTP(writer, request)
			return
		}
		if request.URL.Path == "/favicon.ico" {
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		if !api.hasValidSession(request) {
			if strings.HasPrefix(request.URL.Path, "/api/") {
				writeAPIError(writer, http.StatusUnauthorized, "login_required", "请先登录")
				return
			}
			http.Redirect(writer, request, "/login", http.StatusSeeOther)
			return
		}
		next.ServeHTTP(writer, request)
	})
}

func (api *webAPI) loginCredentials() (string, string, string) {
	return os.Getenv(api.cfg.Web.UsernameEnv), os.Getenv(api.cfg.Web.PasswordEnv), os.Getenv(api.cfg.Web.SessionSecretEnv)
}

func (api *webAPI) validateLoginEnvironment() error {
	username, password, secret := api.loginCredentials()
	if strings.TrimSpace(username) == "" {
		return fmt.Errorf("Web 登录账号未配置: %s", api.cfg.Web.UsernameEnv)
	}
	if len(password) < 12 {
		return fmt.Errorf("Web 登录密码未配置或少于 12 个字符: %s", api.cfg.Web.PasswordEnv)
	}
	if len(secret) < 32 {
		return fmt.Errorf("Web 会话密钥未配置或少于 32 个字符: %s", api.cfg.Web.SessionSecretEnv)
	}
	return nil
}

func secureStringEqual(provided, expected string) bool {
	providedHash := sha256.Sum256([]byte(provided))
	expectedHash := sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(providedHash[:], expectedHash[:]) == 1
}

func (api *webAPI) sessionSignature(expires string) []byte {
	username, _, secret := api.loginCredentials()
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(username + "\n" + expires))
	return mac.Sum(nil)
}

func (api *webAPI) newSessionToken(expires time.Time) string {
	expiresValue := strconv.FormatInt(expires.Unix(), 10)
	signature := base64.RawURLEncoding.EncodeToString(api.sessionSignature(expiresValue))
	return expiresValue + "." + signature
}

func (api *webAPI) hasValidSession(request *http.Request) bool {
	cookie, err := request.Cookie(webSessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	parts := strings.Split(cookie.Value, ".")
	if len(parts) != 2 {
		return false
	}
	expiresUnix, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return false
	}
	expires := time.Unix(expiresUnix, 0)
	now := time.Now()
	if !expires.After(now) || expires.After(now.Add(webSessionTTL+time.Minute)) {
		return false
	}
	provided, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	return hmac.Equal(provided, api.sessionSignature(parts[0]))
}

func (api *webAPI) setSessionCookie(writer http.ResponseWriter, request *http.Request) {
	expires := time.Now().Add(webSessionTTL)
	http.SetCookie(writer, &http.Cookie{
		Name:     webSessionCookieName,
		Value:    api.newSessionToken(expires),
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(webSessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   request.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}

func clearSessionCookie(writer http.ResponseWriter, request *http.Request) {
	http.SetCookie(writer, &http.Cookie{
		Name:     webSessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   request.TLS != nil,
		SameSite: http.SameSiteStrictMode,
	})
}

func (api *webAPI) writeLoginPage(writer http.ResponseWriter, request *http.Request, status int, failed bool) {
	page := loginHTML
	message := ""
	if failed {
		message = `<div class="login-error" role="alert">账号或密码错误，请重试。</div>`
	}
	page = strings.Replace(page, "<!--LOGIN_ERROR-->", message, 1)
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
	writer.WriteHeader(status)
	if request.Method != http.MethodHead {
		_, _ = io.WriteString(writer, page)
	}
}

func (api *webAPI) handleLogin(writer http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodGet || request.Method == http.MethodHead {
		if api.hasValidSession(request) {
			http.Redirect(writer, request, "/", http.StatusSeeOther)
			return
		}
		api.writeLoginPage(writer, request, http.StatusOK, false)
		return
	}
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, http.MethodGet, http.MethodHead, http.MethodPost)
		return
	}
	request.Body = http.MaxBytesReader(writer, request.Body, 64<<10)
	if err := request.ParseForm(); err != nil {
		api.writeLoginPage(writer, request, http.StatusBadRequest, true)
		return
	}
	username, password, _ := api.loginCredentials()
	if !secureStringEqual(request.FormValue("username"), username) || !secureStringEqual(request.FormValue("password"), password) {
		api.writeLoginPage(writer, request, http.StatusUnauthorized, true)
		return
	}
	api.setSessionCookie(writer, request)
	http.Redirect(writer, request, "/", http.StatusSeeOther)
}

func (api *webAPI) handleLogout(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, http.MethodPost)
		return
	}
	clearSessionCookie(writer, request)
	http.Redirect(writer, request, "/login", http.StatusSeeOther)
}

func (api *webAPI) handleRoot(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path == "/favicon.ico" {
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	pagePath := strings.TrimSuffix(request.URL.Path, "/")
	page := dashboardHTML
	switch pagePath {
	case "":
	case "/protocols":
		page = protocolsHTML
	case "/protocols/modbus", "/protocols/s7", "/protocols/opcua", "/protocols/iec61850", "/protocols/mqtt", "/protocols/http":
		page = protocolDetailHTML
	default:
		writeAPIError(writer, http.StatusNotFound, "not_found", "接口不存在")
		return
	}
	if request.Method != http.MethodGet && request.Method != http.MethodHead {
		methodNotAllowed(writer, http.MethodGet)
		return
	}
	writer.Header().Set("Content-Type", "text/html; charset=utf-8")
	writer.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'")
	writer.WriteHeader(http.StatusOK)
	if request.Method == http.MethodGet {
		_, _ = io.WriteString(writer, page)
	}
}

func (api *webAPI) handleHealth(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, http.MethodGet)
		return
	}
	snapshot := api.store.Snapshot(0)
	available := 0
	for _, device := range snapshot.Devices {
		if device.Enabled && device.Fault != "offline" {
			available++
		}
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"ok":                true,
		"version":           appVersion,
		"name":              api.cfg.Name,
		"uptime":            time.Since(api.store.StartedAt()).Round(time.Millisecond).String(),
		"devices_total":     len(snapshot.Devices),
		"devices_available": available,
		"generated_at":      time.Now(),
	})
}

func (api *webAPI) handleState(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, http.MethodGet)
		return
	}
	eventLimit := 30
	if raw := request.URL.Query().Get("events"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 || value > 100 {
			writeAPIError(writer, http.StatusBadRequest, "invalid_events", "events 必须是 0 到 100 的整数")
			return
		}
		eventLimit = value
	}
	writeJSON(writer, http.StatusOK, api.store.Snapshot(eventLimit))
}

func (api *webAPI) handleConfig(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, http.MethodGet)
		return
	}
	usernameConfigured := api.cfg.MQTT.UsernameEnv != "" && os.Getenv(api.cfg.MQTT.UsernameEnv) != ""
	passwordConfigured := api.cfg.MQTT.PasswordEnv != "" && os.Getenv(api.cfg.MQTT.PasswordEnv) != ""
	writeJSON(writer, http.StatusOK, map[string]any{
		"name":          api.cfg.Name,
		"version":       appVersion,
		"public_host":   api.cfg.PublicHost,
		"tick_interval": api.cfg.TickInterval,
		"storage": map[string]any{
			"type":    "sqlite",
			"enabled": strings.TrimSpace(api.cfg.DatabaseFile) != "",
		},
		"web": map[string]any{
			"listen":         api.cfg.Web.Listen,
			"login_required": true,
			"session_hours":  int(webSessionTTL / time.Hour),
		},
		"modbus":   api.cfg.Modbus,
		"s7":       api.cfg.S7,
		"opcua":    api.cfg.OPCUA,
		"iec61850": api.cfg.IEC61850,
		"mqtt": map[string]any{
			"broker":              api.cfg.MQTT.Broker,
			"client_id":           api.cfg.MQTT.ClientID,
			"publish_topic":       api.cfg.MQTT.PublishTopic,
			"command_topic":       api.cfg.MQTT.CommandTopic,
			"username_configured": usernameConfigured,
			"password_configured": passwordConfigured,
		},
	})
}

func (api *webAPI) handleMQTTCredentials(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, http.MethodGet)
		return
	}
	username := os.Getenv(api.cfg.MQTT.UsernameEnv)
	password := os.Getenv(api.cfg.MQTT.PasswordEnv)
	if username == "" || password == "" {
		writeAPIError(writer, http.StatusServiceUnavailable, "mqtt_credentials_unavailable", "MQTT 账号或密码未配置")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"username": username,
		"password": password,
	})
}

func (api *webAPI) handleDeviceCollection(writer http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodGet {
		writeJSON(writer, http.StatusOK, map[string]any{"devices": api.store.Snapshot(0).Devices})
		return
	}
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, http.MethodGet, http.MethodPost)
		return
	}
	var input deviceCreateRequest
	if err := decodeJSON(writer, request, &input); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	deviceID := strings.TrimSpace(input.ID)
	restEndpoint := ""
	if deviceID != "" {
		restEndpoint = fmt.Sprintf("http://%s:%s/api/v1/devices/%s", api.cfg.PublicHost, portOf(api.cfg.Web.Listen), deviceID)
	}
	configuredEndpoint := strings.TrimSpace(input.Endpoint)
	endpoint := configuredEndpoint
	if endpoint == "" {
		endpoint = restEndpoint
	}
	endpoints := make(map[string]string, len(input.Endpoints)+2)
	for key, value := range input.Endpoints {
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if key != "" && value != "" {
			endpoints[key] = value
		}
	}
	if restEndpoint != "" {
		endpoints["http"] = restEndpoint
	}
	protocolKey := strings.ToLower(strings.TrimSpace(input.Protocol))
	if configuredEndpoint != "" && endpoints[protocolKey] == "" {
		switch protocolKey {
		case "modbus", "s7", "opcua", "mqtt":
			endpoints[protocolKey] = configuredEndpoint
		}
	}
	device := &Device{
		ID:          input.ID,
		Name:        input.Name,
		Protocol:    input.Protocol,
		Description: input.Description,
		Endpoint:    endpoint,
		Endpoints:   endpoints,
		Enabled:     enabled,
		Mode:        "auto",
		Fault:       "none",
	}
	if err := api.store.AddDevice(device, "web"); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errPointPersistence) {
			status = http.StatusInternalServerError
		} else if err.Error() == "device already exists" {
			status = http.StatusConflict
		}
		writeAPIError(writer, status, "device_create_failed", err.Error())
		return
	}
	created, _ := api.store.DeviceSnapshot(device.ID)
	writeJSON(writer, http.StatusCreated, map[string]any{"ok": true, "device": created})
}

func (api *webAPI) handleDevices(writer http.ResponseWriter, request *http.Request) {
	path := strings.Trim(strings.TrimPrefix(request.URL.Path, "/api/v1/devices/"), "/")
	if path == "" {
		writeAPIError(writer, http.StatusNotFound, "not_found", "缺少设备 ID")
		return
	}
	parts := strings.Split(path, "/")
	switch {
	case len(parts) == 1:
		api.handleDevice(writer, request, parts[0])
	case len(parts) == 2 && parts[1] == "points":
		api.handlePointCollection(writer, request, parts[0])
	case len(parts) == 3 && parts[1] == "points":
		api.handlePoint(writer, request, parts[0], parts[2])
	default:
		writeAPIError(writer, http.StatusNotFound, "not_found", "设备接口不存在")
	}
}

func (api *webAPI) handleDevice(writer http.ResponseWriter, request *http.Request, deviceID string) {
	if request.Method == http.MethodGet {
		device, ok := api.store.DeviceSnapshot(deviceID)
		if !ok {
			writeAPIError(writer, http.StatusNotFound, "unknown_device", "设备不存在")
			return
		}
		writeJSON(writer, http.StatusOK, device)
		return
	}
	if request.Method != http.MethodPatch && request.Method != http.MethodPut {
		methodNotAllowed(writer, http.MethodGet, http.MethodPatch, http.MethodPut)
		return
	}

	var input deviceUpdateRequest
	if err := decodeJSON(writer, request, &input); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if input.Enabled == nil && input.Mode == nil && input.Fault == nil {
		writeAPIError(writer, http.StatusBadRequest, "empty_update", "至少提供 enabled、mode 或 fault")
		return
	}
	mode, fault := "", ""
	if input.Mode != nil {
		mode = *input.Mode
	}
	if input.Fault != nil {
		fault = *input.Fault
	}
	if err := api.store.SetDevice(deviceID, input.Enabled, mode, fault, "web"); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errPointPersistence) {
			status = http.StatusInternalServerError
		} else if err.Error() == "unknown device" {
			status = http.StatusNotFound
		}
		writeAPIError(writer, status, "device_update_failed", err.Error())
		return
	}
	device, _ := api.store.DeviceSnapshot(deviceID)
	writeJSON(writer, http.StatusOK, map[string]any{"ok": true, "device": device})
}

func (api *webAPI) handlePointCollection(writer http.ResponseWriter, request *http.Request, deviceID string) {
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, http.MethodPost)
		return
	}
	var input pointCreateRequest
	if err := decodeJSON(writer, request, &input); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	point := &Point{
		ID:           input.ID,
		Name:         input.Name,
		Category:     input.Category,
		DatabaseType: input.DatabaseType,
		Type:         input.Type,
		Unit:         input.Unit,
		Value:        input.Value,
		Writable:     input.Writable,
		Auto:         input.Auto,
		Address:      input.Address,
		Min:          input.Min,
		Max:          input.Max,
		Remark:       input.Remark,
		Logic:        input.Logic,
		DependsOn:    input.DependsOn,
	}
	value, err := api.store.AddPoint(deviceID, point, "web")
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errPointPersistence) {
			status = http.StatusInternalServerError
		}
		switch err.Error() {
		case "unknown device":
			status = http.StatusNotFound
		case "point already exists":
			status = http.StatusConflict
		}
		writeAPIError(writer, status, "point_create_failed", err.Error())
		return
	}
	device, _ := api.store.DeviceSnapshot(deviceID)
	var created *Point
	for _, candidate := range device.Points {
		if candidate.ID == point.ID {
			created = candidate
			break
		}
	}
	writeJSON(writer, http.StatusCreated, map[string]any{
		"ok":        true,
		"device_id": deviceID,
		"point_id":  point.ID,
		"value":     value,
		"point":     created,
	})
}

func (api *webAPI) handlePoint(writer http.ResponseWriter, request *http.Request, deviceID, pointID string) {
	if request.Method == http.MethodDelete {
		if err := api.store.DeletePoint(deviceID, pointID, "web"); err != nil {
			status := http.StatusBadRequest
			if err.Error() == "unknown device" || err.Error() == "unknown point" {
				status = http.StatusNotFound
			} else if errors.Is(err, errPointPersistence) {
				status = http.StatusInternalServerError
			}
			writeAPIError(writer, status, "point_delete_failed", err.Error())
			return
		}
		writeJSON(writer, http.StatusOK, map[string]any{"ok": true, "device_id": deviceID, "point_id": pointID})
		return
	}
	if request.Method != http.MethodPatch && request.Method != http.MethodPut && request.Method != http.MethodPost {
		methodNotAllowed(writer, http.MethodPatch, http.MethodPut, http.MethodPost, http.MethodDelete)
		return
	}
	var input pointUpdateRequest
	if err := decodeJSON(writer, request, &input); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if input.ID != nil && strings.TrimSpace(*input.ID) != pointID {
		writeAPIError(writer, http.StatusBadRequest, "point_update_failed", "point id must match request path")
		return
	}
	if request.Method != http.MethodPost && input.hasDefinitionFields() {
		device, ok := api.store.DeviceSnapshot(deviceID)
		if !ok {
			writeAPIError(writer, http.StatusNotFound, "unknown_device", "设备不存在")
			return
		}
		var replacement *Point
		for _, point := range device.Points {
			if point.ID == pointID {
				replacement = point
				break
			}
		}
		if replacement == nil {
			writeAPIError(writer, http.StatusNotFound, "unknown_point", "点位不存在")
			return
		}
		if err := input.apply(replacement); err != nil {
			writeAPIError(writer, http.StatusBadRequest, "point_update_failed", err.Error())
			return
		}
		updated, err := api.store.UpdatePointDefinition(deviceID, pointID, replacement, "web")
		if err != nil {
			status := http.StatusBadRequest
			if err.Error() == "unknown device" || err.Error() == "unknown point" {
				status = http.StatusNotFound
			} else if errors.Is(err, errPointPersistence) {
				status = http.StatusInternalServerError
			}
			writeAPIError(writer, status, "point_update_failed", err.Error())
			return
		}
		writeJSON(writer, http.StatusOK, map[string]any{
			"ok": true, "device_id": deviceID, "point_id": pointID, "value": updated.Value, "point": updated,
		})
		return
	}
	if len(input.Value) == 0 {
		writeAPIError(writer, http.StatusBadRequest, "missing_value", "缺少 value")
		return
	}
	requestedValue, err := decodePointValue(input.Value)
	if err != nil {
		writeAPIError(writer, http.StatusBadRequest, "missing_value", err.Error())
		return
	}
	value, err := api.store.SetPoint(deviceID, pointID, requestedValue, "web", false)
	if err != nil {
		status := http.StatusBadRequest
		if err.Error() == "unknown device" || err.Error() == "unknown point" {
			status = http.StatusNotFound
		} else if errors.Is(err, errPointPersistence) {
			status = http.StatusInternalServerError
		}
		writeAPIError(writer, status, "point_update_failed", err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{
		"ok":        true,
		"device_id": deviceID,
		"point_id":  pointID,
		"value":     value,
	})
}

func (api *webAPI) handleScenarios(writer http.ResponseWriter, request *http.Request) {
	if request.Method == http.MethodGet {
		writeJSON(writer, http.StatusOK, map[string]any{
			"scenarios": []map[string]string{
				{"id": "normal", "name": "正常运行"},
				{"id": "high-load", "name": "高负载与噪声"},
				{"id": "network-fault", "name": "网络故障"},
				{"id": "stale-data", "name": "数据停滞"},
			},
		})
		return
	}
	if request.Method != http.MethodPost {
		methodNotAllowed(writer, http.MethodGet, http.MethodPost)
		return
	}
	var input scenarioRequest
	if err := decodeJSON(writer, request, &input); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	if err := api.store.ApplyScenario(input.Name, "web"); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "scenario_failed", err.Error())
		return
	}
	writeJSON(writer, http.StatusOK, map[string]any{"ok": true, "scenario": input.Name})
}

func (api *webAPI) handleHTTPDeviceTelemetry(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		methodNotAllowed(writer, http.MethodGet)
		return
	}
	if !api.store.IsAvailable(heatingStationDeviceID) {
		err := errors.New("HTTP device unavailable")
		api.store.RecordRequest(heatingStationDeviceID, "read", 0, 0, err)
		writeAPIError(writer, http.StatusServiceUnavailable, "device_unavailable", err.Error())
		return
	}
	device, ok := api.store.DeviceSnapshot(heatingStationDeviceID)
	if !ok {
		writeAPIError(writer, http.StatusNotFound, "unknown_device", "HTTP 设备不存在")
		return
	}
	telemetry := make(map[string]any, len(device.Points))
	quality := "good"
	for _, point := range device.Points {
		key, _ := parseHTTPPointAddress(point.Address["http"], point.ID)
		if _, duplicate := telemetry[key]; !duplicate {
			telemetry[key] = point.Value
		}
		if point.Quality != "good" {
			quality = point.Quality
		}
	}
	payload := map[string]any{
		"device_id": heatingStationDeviceID,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"quality":   quality,
		"telemetry": telemetry,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "marshal_failed", err.Error())
		return
	}
	api.store.RecordRequest(heatingStationDeviceID, "read", 0, len(body), nil)
	writeJSONBytes(writer, http.StatusOK, body)
}

func (api *webAPI) handleHTTPDeviceControl(writer http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodPost && request.Method != http.MethodPatch {
		methodNotAllowed(writer, http.MethodPost, http.MethodPatch)
		return
	}
	if !api.store.IsAvailable(heatingStationDeviceID) {
		err := errors.New("HTTP device unavailable")
		api.store.RecordRequest(heatingStationDeviceID, "write", 0, 0, err)
		writeAPIError(writer, http.StatusServiceUnavailable, "device_unavailable", err.Error())
		return
	}

	var input map[string]any
	if err := decodeJSON(writer, request, &input); err != nil {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json", err.Error())
		return
	}
	values := input
	if nested, ok := input["values"].(map[string]any); ok {
		values = nested
	} else if pointID, ok := input["point"].(string); ok {
		value, exists := input["value"]
		if !exists {
			writeAPIError(writer, http.StatusBadRequest, "missing_value", "缺少 value")
			return
		}
		values = map[string]any{pointID: value}
	}

	device, _ := api.store.DeviceSnapshot(heatingStationDeviceID)
	aliases := httpControlPointIDs(device.Points)
	applied := make(map[string]any)
	failures := make(map[string]string)
	persistenceFailed := false
	for requestedID, value := range values {
		if requestedID == "point" || requestedID == "value" || requestedID == "values" {
			continue
		}
		pointID := aliases[requestedID]
		if pointID == "" {
			pointID = requestedID
		}
		normalized, err := api.store.SetPoint(heatingStationDeviceID, pointID, value, "http", true)
		if err != nil {
			failures[requestedID] = err.Error()
			if errors.Is(err, errPointPersistence) {
				persistenceFailed = true
				break
			}
			continue
		}
		applied[requestedID] = normalized
	}
	if persistenceFailed {
		writeJSON(writer, http.StatusInternalServerError, map[string]any{
			"ok": false, "error": "persistence_failed", "message": "SQLite 写入失败",
			"applied": applied, "errors": failures,
		})
		return
	}
	if len(applied) == 0 {
		writeAPIError(writer, http.StatusBadRequest, "control_failed", mapErrorMessage(failures, "没有可写点位"))
		return
	}
	status := http.StatusOK
	if len(failures) > 0 {
		status = http.StatusMultiStatus
	}
	writeJSON(writer, status, map[string]any{"ok": len(failures) == 0, "applied": applied, "errors": failures})
}

func decodeJSON(writer http.ResponseWriter, request *http.Request, destination any) error {
	request.Body = http.MaxBytesReader(writer, request.Body, 1<<20)
	decoder := json.NewDecoder(request.Body)
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		if errors.Is(err, io.EOF) {
			return errors.New("请求体不能为空")
		}
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("请求体只能包含一个 JSON 对象")
	}
	return nil
}

func methodNotAllowed(writer http.ResponseWriter, methods ...string) {
	writer.Header().Set("Allow", strings.Join(methods, ", "))
	writeAPIError(writer, http.StatusMethodNotAllowed, "method_not_allowed", "请求方法不支持")
}

func writeAPIError(writer http.ResponseWriter, status int, code string, message string) {
	writeJSON(writer, status, map[string]any{"ok": false, "error": code, "message": message})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	body, err := json.Marshal(value)
	if err != nil {
		status = http.StatusInternalServerError
		body = []byte("{\"ok\":false,\"error\":\"marshal_failed\"}")
	}
	writeJSONBytes(writer, status, body)
}

func writeJSONBytes(writer http.ResponseWriter, status int, body []byte) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_, _ = writer.Write(body)
}

func mapErrorMessage(values map[string]string, fallback string) string {
	if len(values) == 0 {
		return fallback
	}
	parts := make([]string, 0, len(values))
	for key, value := range values {
		parts = append(parts, key+": "+value)
	}
	return strings.Join(parts, "; ")
}

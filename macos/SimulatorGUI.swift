import SwiftUI
import AppKit
import UniformTypeIdentifiers

struct PointRow: Identifiable {
    let id: String
    let name: String
    let category: String
    let type: String
    let value: String
    let unit: String
    let quality: String
    let writable: Bool
    let auto: Bool
    let minimum: Double?
    let maximum: Double?
    let address: [String: String]
    let custom: Bool
}

struct DeviceRow: Identifiable {
    let id: String
    let name: String
    let protocolName: String
    let description: String
    let endpoint: String
    let points: [PointRow]
}

struct DeviceDraft {
    var id = ""
    var name = ""
    var protocolName = "virtual"
    var description = ""
    var endpoint = ""
}

enum ModbusArea: String, CaseIterable, Identifiable {
    case holding = "HR"
    case input = "IR"
    case coil = "COIL"
    case discrete = "DI"

    var id: String { rawValue }
    var title: String {
        switch self {
        case .holding: "Holding Register（保持寄存器）"
        case .input: "Input Register（输入寄存器）"
        case .coil: "Coil（线圈）"
        case .discrete: "Discrete Input（离散输入）"
        }
    }
    var token: String { self == .coil ? "Coil" : rawValue }
    var logicalBase: Int {
        switch self {
        case .holding: 40001
        case .input: 30001
        case .coil: 1
        case .discrete: 10001
        }
    }
    var functions: String {
        switch self {
        case .holding: "读 FC03 · 写 FC06 / FC16"
        case .input: "读 FC04 · 无写功能码"
        case .coil: "读 FC01 · 写 FC05 / FC15"
        case .discrete: "读 FC02 · 无写功能码"
        }
    }
    var supportsWrite: Bool { self == .holding || self == .coil }
    var supportsScale: Bool { self == .holding || self == .input }
    func supports(pointType: String) -> Bool {
        supportsScale ? pointType == "float" || pointType == "integer" : pointType == "boolean" || pointType == "integer"
    }
}

enum ProtocolKind: String {
    case modbus
    case s7
    case opcua
    case mqtt
    case http
    case iec61850

    var title: String {
        switch self {
        case .modbus: "Modbus TCP"
        case .s7: "S7comm"
        case .opcua: "OPC UA"
        case .mqtt: "MQTT"
        case .http: "HTTP / Web"
        case .iec61850: "IEC 61850"
        }
    }

    var addressKey: String { rawValue }

    var endpointNote: String {
        switch self {
        case .modbus: "Unit ID 1 · 零基偏移"
        case .s7: "Rack 0 · Slot 1 · DB1"
        case .opcua: "Namespace 2"
        case .mqtt: "遥测发布与命令订阅"
        case .http: "REST API 与本地管理端"
        case .iec61850: "Linux 构建启用 · FC=MX 只读"
        }
    }

    func endpoint(mqttBroker: String) -> String {
        switch self {
        case .modbus: "127.0.0.1:1502"
        case .s7: "127.0.0.1:1102"
        case .opcua: "opc.tcp://127.0.0.1:4840"
        case .mqtt: mqttBroker
        case .http: "http://127.0.0.1:18082"
        case .iec61850: "127.0.0.1:8102"
        }
    }

    func access(for point: PointRow) -> String {
        switch self {
        case .modbus:
            switch modbusArea(for: point.address[addressKey] ?? "") {
            case .holding: return point.writable ? "FC03 读 · FC06/FC16 写" : "FC03 · 只读"
            case .input: return "FC04 · 只读"
            case .coil: return point.writable ? "FC01 读 · FC05/FC15 写" : "FC01 · 只读"
            case .discrete: return "FC02 · 只读"
            case nil: return point.writable ? "读写" : "只读"
            }
        case .s7: return point.writable ? "读取 · 写入" : "只读"
        case .opcua: return point.writable ? "Read · Write" : "Read"
        case .mqtt: return point.writable ? "发布遥测 · 接收命令" : "发布遥测"
        case .http: return point.writable ? "GET 遥测 · POST 控制" : "GET 遥测"
        case .iec61850: return "FC=MX · 只读"
        }
    }

    private func modbusArea(for address: String) -> ModbusArea? {
        let token = (address.split(separator: "/").last.map(String.init) ?? address)
            .trimmingCharacters(in: .whitespacesAndNewlines).uppercased()
        return ModbusArea.allCases.first { token.hasPrefix($0.rawValue) }
    }
}

enum ProtocolPointCSV {
    static func make(kind: ProtocolKind, points: [PointRow], deviceID: String = "heating-station") -> String {
        let nativeHeaders = ProtocolNativeMapping.headers(for: kind)
        let headers = ["点位标识", "名称", "分类", "数据类型", nativeHeaders.primary, nativeHeaders.secondary,
                       nativeHeaders.access, "实时值", "单位", "质量"]
        let records = points.map { point in
            let mapping = ProtocolNativeMapping.make(kind: kind, point: point, deviceID: deviceID)
            return [point.id, point.name, point.category, point.type, mapping.primary, mapping.secondary,
                    mapping.access, point.value, point.unit, point.quality]
        }
        return "\u{FEFF}" + ([headers] + records).map { $0.map(escape).joined(separator: ",") }.joined(separator: "\r\n") + "\r\n"
    }

    private static func escape(_ value: String) -> String {
        let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
        let safe = trimmed.first.map { "=+-@".contains($0) } == true && Double(trimmed) == nil ? "'" + value : value
        return "\"" + safe.replacingOccurrences(of: "\"", with: "\"\"") + "\""
    }
}

struct ProtocolNativeMapping {
    let primary: String
    let secondary: String
    let access: String

    static func headers(for kind: ProtocolKind) -> (primary: String, secondary: String, access: String) {
        switch kind {
        case .modbus: ("数据区", "逻辑地址 / 零基偏移", "功能码 / 权限")
        case .s7: ("区域 / DB", "地址 / 偏移 / 类型", "访问权限")
        case .opcua: ("Namespace", "NodeId", "访问级别")
        case .mqtt: ("遥测 Topic 字段", "命令 Topic 字段", "方向 / 权限")
        case .http: ("遥测字段", "资源路径 / 控制字段", "方法 / 权限")
        case .iec61850: ("逻辑节点 / 对象", "ObjectReference", "FC / 权限")
        }
    }

    static func make(kind: ProtocolKind, point: PointRow, deviceID: String) -> ProtocolNativeMapping {
        let address = point.address[kind.addressKey] ?? ""
        let mapping: ProtocolNativeMapping
        switch kind {
        case .modbus: mapping = modbus(address, point: point)
        case .s7: mapping = s7(address, point: point)
        case .opcua: mapping = opcua(address, point: point)
        case .mqtt: mapping = mqtt(address, point: point)
        case .http: mapping = http(address, point: point, deviceID: deviceID)
        case .iec61850: mapping = iec61850(address, point: point)
        }
        guard deviceID != "heating-station", kind != .http else { return mapping }
        return ProtocolNativeMapping(primary: mapping.primary, secondary: mapping.secondary,
                                     access: "未暴露 · 仅映射（\(mapping.access)）")
    }

    private static func modbus(_ address: String, point: PointRow) -> ProtocolNativeMapping {
        let parts = split(address)
        let mapping = parts.last ?? address
        let token = mapping.split(whereSeparator: \.isWhitespace).first.map(String.init) ?? ""
        guard let area = ModbusArea.allCases.first(where: { token.uppercased().hasPrefix($0.rawValue) }) else {
            return ProtocolNativeMapping(primary: "未解析映射", secondary: address, access: ProtocolKind.modbus.access(for: point))
        }
        let offset = String(token.dropFirst(area.rawValue.count))
        let logical = parts.count > 1 ? parts[0] : String(format: "%05d", area.logicalBase + (Int(offset) ?? 0))
        let scaled = mapping.replacingOccurrences(of: "x", with: "×", options: .caseInsensitive)
        let scaleParts = scaled.split(separator: "×", maxSplits: 1).map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }
        let scale = scaleParts.count == 2 ? "×\(scaleParts[1])" : "×1"
        return ProtocolNativeMapping(primary: area.title, secondary: "\(logical) · \(area.rawValue)\(offset)\n零基偏移 \(offset) · 缩放 \(scale)",
                                     access: ProtocolKind.modbus.access(for: point))
    }

    private static func s7(_ address: String, point: PointRow) -> ProtocolNativeMapping {
        let parts = split(address)
        let location = parts.first ?? address
        let type = parts.count > 1 ? parts[1] : (location.uppercased().contains(".DBX") ? "BOOL" : "REAL")
        let locationParts = location.split(separator: ".", maxSplits: 1).map(String.init)
        guard locationParts.count == 2, locationParts[0].uppercased().hasPrefix("DB") else {
            return ProtocolNativeMapping(primary: "未解析映射", secondary: address, access: ProtocolKind.s7.access(for: point))
        }
        let storage = locationParts[1].uppercased()
        let prefix = ["DBD", "DBW", "DBB", "DBX"].first { storage.hasPrefix($0) } ?? "DB"
        let area = ["DBD": "双字", "DBW": "字", "DBB": "字节", "DBX": "位"][prefix] ?? "数据块"
        let offset = String(storage.dropFirst(prefix.count))
        return ProtocolNativeMapping(primary: "\(area)（\(prefix)）· \(locationParts[0])",
                                     secondary: "\(location)\n偏移 \(offset) · \(type)", access: ProtocolKind.s7.access(for: point))
    }

    private static func opcua(_ address: String, point: PointRow) -> ProtocolNativeMapping {
        let fields = address.split(separator: ";").map(String.init)
        let namespace = fields.first(where: { $0.lowercased().hasPrefix("ns=") }) ?? "未指定"
        let nodeID = fields.contains(where: { $0.lowercased().hasPrefix("s=") || $0.lowercased().hasPrefix("i=") }) ? address : "\(address)（映射元数据）"
        return ProtocolNativeMapping(primary: namespace, secondary: nodeID, access: ProtocolKind.opcua.access(for: point))
    }

    private static func mqtt(_ address: String, point: PointRow) -> ProtocolNativeMapping {
        let fields = split(address)
        let telemetry = fields.first(where: { $0.lowercased().hasPrefix("telemetry.") })
            ?? (address.isEmpty ? "telemetry.\(point.id)（默认）" : "\(address)（映射元数据）")
        let command = fields.first(where: { $0.lowercased().hasPrefix("command.") })
            ?? (point.writable ? "command.\(point.id)（默认）" : "—（只发布）")
        return ProtocolNativeMapping(primary: telemetry, secondary: command, access: ProtocolKind.mqtt.access(for: point))
    }

    private static func http(_ address: String, point: PointRow, deviceID: String) -> ProtocolNativeMapping {
        let fields = split(address)
        let telemetry = fields.first(where: { $0.lowercased().hasPrefix("telemetry.") }) ?? "telemetry.\(point.id)（默认）"
        let control = fields.first(where: { $0.lowercased().hasPrefix("control.") })
            ?? (point.writable ? "control.\(point.id)（默认）" : nil)
        let writePath = control.map {
            deviceID == "heating-station" ? "\nPOST /api/v1/http-device/control · \($0)"
                : "\nPOST /api/v1/devices/\(deviceID)/points/\(point.id) · \($0)"
        } ?? ""
        let paths = (deviceID == "heating-station" ? "GET /api/v1/http-device/telemetry" : "GET /api/v1/devices/\(deviceID)") + writePath
        return ProtocolNativeMapping(primary: telemetry, secondary: paths, access: ProtocolKind.http.access(for: point))
    }

    private static func iec61850(_ address: String, point: PointRow) -> ProtocolNativeMapping {
        let reference = address.replacingOccurrences(of: " [MX]", with: "")
        let halves = reference.split(separator: "/", maxSplits: 1).map(String.init)
        let objectParts = (halves.count == 2 ? halves[1] : reference).split(separator: ".").map(String.init)
        let logicalObject = objectParts.prefix(2).joined(separator: " / ")
        let primary = halves.count == 2 ? "\(halves[0])\n\(logicalObject)" : logicalObject
        return ProtocolNativeMapping(primary: primary.isEmpty ? "未解析映射" : primary, secondary: reference,
                                     access: ProtocolKind.iec61850.access(for: point))
    }

    private static func split(_ address: String) -> [String] {
        address.components(separatedBy: "/").map { $0.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty }
    }
}

struct PointDraft {
    var id = ""
    var name = ""
    var category = "自定义"
    var type = "float"
    var value = "0"
    var unit = ""
    var minimum = ""
    var maximum = ""
    var writable = true
    var auto = false
    var modbusArea = ""
    var modbusOffset = ""
    var modbusScale = "1"
    var originalModbus = ""
    var s7 = ""
    var opcua = ""
    var mqtt = ""
    var http = ""
    var iec61850 = ""
    var custom = true

    var modbus: String {
        guard let area = ModbusArea(rawValue: modbusArea) else { return originalModbus }
        guard let offset = UInt16(modbusOffset.trimmingCharacters(in: .whitespacesAndNewlines)) else { return "" }
        let rawScale = modbusScale.trimmingCharacters(in: .whitespacesAndNewlines)
        let suffix = !area.supportsScale || Double(rawScale) == 1 ? "" : " ×\(rawScale)"
        return String(format: "%05d / %@%d%@", area.logicalBase + Int(offset), area.token, offset, suffix)
    }

    var hasValidModbus: Bool {
        guard !modbusArea.isEmpty else { return true }
        guard let area = ModbusArea(rawValue: modbusArea),
              UInt16(modbusOffset.trimmingCharacters(in: .whitespacesAndNewlines)) != nil else { return false }
        if !area.supportsScale { return true }
        guard let scale = Double(modbusScale.trimmingCharacters(in: .whitespacesAndNewlines)) else { return false }
        return scale.isFinite && scale > 0
    }

    init() {}
    init(_ point: PointRow) {
        id = point.id; name = point.name; category = point.category; type = point.type
        value = point.value; unit = point.unit; writable = point.writable; auto = point.auto
        minimum = point.minimum.map { String(format: "%g", $0) } ?? ""
        maximum = point.maximum.map { String(format: "%g", $0) } ?? ""
        loadModbus(point.address["modbus"] ?? ""); s7 = point.address["s7"] ?? ""
        opcua = point.address["opcua"] ?? ""; mqtt = point.address["mqtt"] ?? ""
        http = point.address["http"] ?? ""; iec61850 = point.address["iec61850"] ?? ""
        custom = point.custom
    }

    private mutating func loadModbus(_ value: String) {
        let address = value.split(separator: "/").last.map(String.init) ?? value
        let fields = address.replacingOccurrences(of: "×", with: " ×")
            .split(whereSeparator: \.isWhitespace).map(String.init)
        guard (1...2).contains(fields.count),
              let area = ModbusArea.allCases.first(where: { fields[0].uppercased().hasPrefix($0.rawValue) }),
              let offset = UInt16(fields[0].dropFirst(area.rawValue.count)) else {
            originalModbus = value
            return
        }
        var scale = "1"
        if fields.count == 2 {
            scale = String(fields[1].dropFirst())
            guard ["×", "X"].contains(String(fields[1].prefix(1)).uppercased()),
                  let number = Double(scale), number.isFinite, number > 0 else {
                originalModbus = value
                return
            }
        }
        modbusArea = area.rawValue
        modbusOffset = String(offset)
        modbusScale = scale
    }
}

enum Page: String, CaseIterable, Identifiable {
    case overview = "运行概览"
    case points = "实时测点"
    case pointConfig = "点位配置"
    case controls = "控制命令"
    case modbus = "Modbus TCP"
    case s7 = "S7comm"
    case opcua = "OPC UA"
    case mqtt = "MQTT"
    case http = "HTTP / Web"
    case iec61850 = "IEC 61850"
    case logs = "运行日志"
    var id: String { rawValue }
    var icon: String {
        switch self {
        case .overview: "gauge.with.dots.needle.67percent"
        case .points: "tablecells"
        case .pointConfig: "square.and.pencil"
        case .controls: "slider.horizontal.3"
        case .modbus: "point.3.connected.trianglepath.dotted"
        case .s7: "memorychip"
        case .opcua: "square.stack.3d.up"
        case .mqtt: "antenna.radiowaves.left.and.right"
        case .http: "network"
        case .iec61850: "bolt.horizontal.circle"
        case .logs: "text.alignleft"
        }
    }

    var protocolKind: ProtocolKind? {
        switch self {
        case .modbus: .modbus
        case .s7: .s7
        case .opcua: .opcua
        case .mqtt: .mqtt
        case .http: .http
        case .iec61850: .iec61850
        default: nil
        }
    }
}

final class SimulatorModel: ObservableObject {
    @Published var running = false
    @Published var connected = false
    @Published var statusText = "准备启动"
    @Published var deviceName = "一号热力站"
    @Published var devices: [DeviceRow] = []
    @Published var selectedDeviceID: String
    @Published var scenario = "normal"
    @Published var points: [PointRow] = []
    @Published var logs: [String] = []
    @Published var commandMessage = ""
    @Published var mqttBroker: String
    @Published var mqttMessage = ""

    let webUsername = "native-app"
    let webPassword = UUID().uuidString + UUID().uuidString

    private var process: Process?
    private var pipe: Pipe?
    private var timer: Timer?
    private var authenticating = false
    private var restartPending = false
    private var pendingDeviceID: String?
    private let session = URLSession(configuration: .ephemeral)
    private let localSessionSecret = UUID().uuidString + UUID().uuidString
    private let scenarios = ["normal", "high-load", "network-fault", "stale-data"]
    private static let selectedDeviceKey = "selectedDeviceID"

    init() {
        mqttBroker = UserDefaults.standard.string(forKey: "mqttBroker") ?? "tcp://127.0.0.1:1883"
        selectedDeviceID = UserDefaults.standard.string(forKey: Self.selectedDeviceKey) ?? "heating-station"
    }

    func start() {
        guard process == nil else { return }
        let task = Process()
        task.executableURL = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/iot-device-simulator")
        var environment = ProcessInfo.processInfo.environment
        environment["IOT_SIM_WEB_USERNAME"] = webUsername
        environment["IOT_SIM_WEB_PASSWORD"] = webPassword
        environment["IOT_SIM_WEB_SESSION_SECRET"] = localSessionSecret
        task.environment = environment

        let output = Pipe()
        pipe = output
        task.standardOutput = output
        task.standardError = output
        output.fileHandleForReading.readabilityHandler = { [weak self] handle in
            let data = handle.availableData
            guard !data.isEmpty, let text = String(data: data, encoding: .utf8) else { return }
            let lines = text.split(whereSeparator: \.isNewline).map(String.init)
            DispatchQueue.main.async {
                self?.logs.append(contentsOf: lines)
                if let count = self?.logs.count, count > 400 { self?.logs.removeFirst(count - 400) }
            }
        }
        task.terminationHandler = { [weak self] task in
            DispatchQueue.main.async {
                let restart = self?.restartPending == true
                self?.process = nil
                self?.running = false
                self?.connected = false
                self?.restartPending = false
                self?.statusText = restart ? "正在应用 MQTT 配置…" : task.terminationStatus == 0 ? "已停止" : "启动失败，检查端口占用"
                if restart { self?.start() }
            }
        }
        do {
            task.arguments = ["-config", try runtimeConfigURL().path]
            try task.run()
            process = task
            running = true
            statusText = "正在连接…"
            timer?.invalidate()
            timer = Timer.scheduledTimer(withTimeInterval: 2, repeats: true) { [weak self] _ in self?.fetchState() }
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.6) { [weak self] in self?.authenticate() }
        } catch {
            statusText = "启动失败：\(error.localizedDescription)"
        }
    }

    func stop() {
        timer?.invalidate(); timer = nil
        pipe?.fileHandleForReading.readabilityHandler = nil
        restartPending = false
        pendingDeviceID = nil
        if process == nil { running = false; connected = false; statusText = "已停止" }
        else { statusText = "正在停止…"; process?.terminate() }
    }

    private func runtimeConfigURL() throws -> URL {
        guard let bundled = Bundle.main.url(forResource: "local-config", withExtension: "json") else {
            throw CocoaError(.fileNoSuchFile)
        }
        let data = try Data(contentsOf: bundled)
        guard var config = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
            throw CocoaError(.fileReadCorruptFile)
        }
        var mqtt = config["mqtt"] as? [String: Any] ?? [:]
        mqtt["broker"] = mqttBroker
        config["mqtt"] = mqtt
        let directory = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("IndustrialProtocolSimulator", isDirectory: true)
        try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
        config["points_file"] = directory.appendingPathComponent("point-definitions.json").path
        config["database_file"] = directory.appendingPathComponent("simulator.db").path
        let destination = directory.appendingPathComponent("runtime-config.json")
        try JSONSerialization.data(withJSONObject: config, options: [.prettyPrinted, .sortedKeys]).write(to: destination, options: .atomic)
        return destination
    }

    func saveMQTTBroker() {
        let value = mqttBroker.trimmingCharacters(in: .whitespacesAndNewlines)
        guard let components = URLComponents(string: value),
              ["tcp", "mqtt"].contains(components.scheme?.lowercased() ?? ""),
              components.host?.isEmpty == false,
              components.user == nil, components.password == nil,
              let port = components.port, (1...65535).contains(port) else {
            mqttMessage = "格式错误，请使用不含账号密码的 tcp://主机:端口"
            return
        }
        mqttBroker = value
        UserDefaults.standard.set(value, forKey: "mqttBroker")
        mqttMessage = "已保存，正在重启模拟器…"
        restart()
    }

    func restart() {
        restartPending = true
        pendingDeviceID = nil
        timer?.invalidate(); timer = nil
        if process == nil { restartPending = false; start() }
        else { process?.terminate() }
    }

    private func authenticate() {
        guard running, !authenticating else { return }
        authenticating = true
        var request = URLRequest(url: URL(string: "http://127.0.0.1:18082/login")!)
        request.httpMethod = "POST"
        request.setValue("application/x-www-form-urlencoded", forHTTPHeaderField: "Content-Type")
        request.httpBody = "username=\(webUsername)&password=\(webPassword)".data(using: .utf8)
        session.dataTask(with: request) { [weak self] _, response, _ in
            DispatchQueue.main.async {
                self?.authenticating = false
                if (response as? HTTPURLResponse)?.statusCode == 200 { self?.fetchState() }
            }
        }.resume()
    }

    func fetchState() {
        guard running else { return }
        session.dataTask(with: URL(string: "http://127.0.0.1:18082/api/v1/state?events=0")!) { [weak self] data, response, _ in
            if (response as? HTTPURLResponse)?.statusCode == 401 {
                DispatchQueue.main.async { self?.authenticate() }
                return
            }
            guard let data,
                  let root = try? JSONSerialization.jsonObject(with: data) as? [String: Any],
                  let rawDevices = root["devices"] as? [[String: Any]] else { return }
            let parsed = rawDevices.compactMap(Self.parseDevice)
            guard !parsed.isEmpty else { return }
            DispatchQueue.main.async {
                guard let self else { return }
                if let pending = self.pendingDeviceID, !parsed.contains(where: { $0.id == pending }) { return }
                self.devices = parsed
                let preferred = self.pendingDeviceID ?? self.selectedDeviceID
                let selected = parsed.contains { $0.id == preferred } ? preferred
                    : parsed.first(where: { $0.id == "heating-station" })?.id ?? parsed[0].id
                self.selectDevice(selected)
                self.scenario = root["scenario"] as? String ?? "normal"
                self.connected = true
                self.statusText = "运行中"
            }
        }.resume()
    }

    func selectDevice(_ id: String) {
        guard !id.isEmpty else { return }
        pendingDeviceID = nil
        selectedDeviceID = id
        UserDefaults.standard.set(id, forKey: Self.selectedDeviceKey)
        guard let device = devices.first(where: { $0.id == id }) else { return }
        deviceName = device.name
        points = device.points
    }

    func createDevice(_ draft: DeviceDraft, completion: @escaping (Bool, String) -> Void) {
        let id = draft.id.trimmingCharacters(in: .whitespacesAndNewlines)
        let name = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty, !name.isEmpty else { completion(false, "设备 ID 和名称不能为空"); return }
        let body: [String: Any] = [
            "id": id,
            "name": name,
            "protocol": draft.protocolName.trimmingCharacters(in: .whitespacesAndNewlines),
            "description": draft.description.trimmingCharacters(in: .whitespacesAndNewlines),
            "endpoint": draft.endpoint.trimmingCharacters(in: .whitespacesAndNewlines),
            "enabled": true
        ]
        request("/api/v1/devices", method: "POST", body: body) { [weak self] ok, message in
            if ok, let self {
                let protocolName = draft.protocolName.trimmingCharacters(in: .whitespacesAndNewlines)
                let endpoint = draft.endpoint.trimmingCharacters(in: .whitespacesAndNewlines)
                self.devices.append(DeviceRow(id: id, name: name, protocolName: protocolName.isEmpty ? "virtual" : protocolName,
                                              description: draft.description.trimmingCharacters(in: .whitespacesAndNewlines), endpoint: endpoint, points: []))
                self.selectDevice(id)
                self.pendingDeviceID = id
                self.fetchState()
            }
            self?.commandMessage = ok ? "\(name) 已创建" : message
            completion(ok, ok ? "设备已创建" : message)
        }
    }

    func openWebConsole() {
        if let url = URL(string: "http://127.0.0.1:18082") {
            NSWorkspace.shared.open(url)
        }
    }

    private static func format(_ raw: Any?) -> String {
        if let bool = raw as? Bool { return bool ? "true" : "false" }
        if let number = raw as? NSNumber {
            let value = number.doubleValue
            return value.rounded() == value ? String(format: "%.0f", value) : String(format: "%.3f", value)
        }
        return String(describing: raw ?? "—")
    }

    private static func parseDevice(_ raw: [String: Any]) -> DeviceRow? {
        guard let id = raw["id"] as? String, !id.isEmpty else { return nil }
        let points = (raw["points"] as? [[String: Any]] ?? []).map(parsePoint)
        return DeviceRow(
            id: id,
            name: raw["name"] as? String ?? id,
            protocolName: raw["protocol"] as? String ?? "",
            description: raw["description"] as? String ?? "",
            endpoint: raw["endpoint"] as? String ?? "",
            points: points
        )
    }

    private static func parsePoint(_ point: [String: Any]) -> PointRow {
        let rawAddress = point["address"] as? [String: Any] ?? [:]
        let address = rawAddress.reduce(into: [String: String]()) { result, item in
            if let value = item.value as? String { result[item.key] = value }
        }
        return PointRow(
            id: point["id"] as? String ?? "",
            name: point["name"] as? String ?? "未命名",
            category: point["category"] as? String ?? "其他",
            type: point["type"] as? String ?? "",
            value: format(point["value"]),
            unit: point["unit"] as? String ?? "",
            quality: point["quality"] as? String ?? "unknown",
            writable: point["writable"] as? Bool ?? false,
            auto: point["auto"] as? Bool ?? false,
            minimum: (point["min"] as? NSNumber)?.doubleValue,
            maximum: (point["max"] as? NSNumber)?.doubleValue,
            address: address,
            custom: point["custom"] as? Bool ?? false
        )
    }

    func applyScenario(_ index: Int) {
        guard scenarios.indices.contains(index) else { return }
        post("/api/v1/scenarios", body: ["name": scenarios[index]]) { [weak self] ok in
            self?.commandMessage = ok ? "场景已应用" : "场景应用失败"
            self?.fetchState()
        }
    }

    func writePoint(_ point: PointRow, text: String) {
        let value: Any?
        switch point.type {
        case "float": value = Double(text)
        case "integer": value = Int(text)
        case "boolean": value = ["true", "1", "on", "是"].contains(text.lowercased()) ? true : ["false", "0", "off", "否"].contains(text.lowercased()) ? false : nil
        default: value = text
        }
        guard let value else { commandMessage = "数值格式不正确"; return }
        let id = point.id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? point.id
        post("/api/v1/devices/\(selectedDevicePath)/points/\(id)", body: ["value": value]) { [weak self] ok in
            self?.commandMessage = ok ? "\(point.name) 写入成功" : "写入失败，请检查范围"
            self?.fetchState()
        }
    }

    func savePoint(_ draft: PointDraft, isNew: Bool, completion: @escaping (Bool) -> Void) {
        let id = draft.id.trimmingCharacters(in: .whitespacesAndNewlines)
        let name = draft.name.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !id.isEmpty, !name.isEmpty else { commandMessage = "点位标识和名称不能为空"; completion(false); return }
        let value: Any?
        switch draft.type {
        case "float": value = Double(draft.value)
        case "integer": value = Int(draft.value)
        case "boolean": value = ["true", "1", "on", "是"].contains(draft.value.lowercased()) ? true : ["false", "0", "off", "否"].contains(draft.value.lowercased()) ? false : nil
        default: value = draft.value
        }
        guard let value else { commandMessage = "初始值格式不正确"; completion(false); return }
        guard draft.hasValidModbus else {
            commandMessage = "Modbus 偏移需为 0…65535，缩放系数需为正数"
            completion(false)
            return
        }
        var address = [String: String]()
        for (key, raw) in ["modbus": draft.modbus, "s7": draft.s7, "opcua": draft.opcua, "mqtt": draft.mqtt, "http": draft.http, "iec61850": draft.iec61850] {
            let text = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            if !text.isEmpty { address[key] = text }
        }
        if isNew {
            if address["opcua"] == nil { address["opcua"] = "ns=2;s=\(id)" }
            if address["mqtt"] == nil { address["mqtt"] = "telemetry.\(id)" + (draft.writable ? " / command.\(id)" : "") }
            if address["http"] == nil { address["http"] = "telemetry.\(id)" + (draft.writable ? " / control.\(id)" : "") }
        }
        var body: [String: Any] = [
            "id": id, "name": name, "category": draft.category, "type": draft.type,
            "unit": draft.unit, "value": value, "writable": draft.writable,
            "auto": draft.auto, "address": address
        ]
        if draft.type == "float" || draft.type == "integer" {
            body["min"] = Double(draft.minimum) ?? NSNull()
            body["max"] = Double(draft.maximum) ?? NSNull()
        } else if !isNew {
            body["min"] = NSNull(); body["max"] = NSNull()
        }
        let encodedID = id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? id
        let pointPath = "/api/v1/devices/\(selectedDevicePath)/points"
        request(isNew ? pointPath : "\(pointPath)/\(encodedID)", method: isNew ? "POST" : "PUT", body: body) { [weak self] ok, message in
            self?.commandMessage = ok ? "\(name) 已保存" : message
            if ok { self?.fetchState() }
            completion(ok)
        }
    }

    func deletePoint(_ point: PointRow, completion: @escaping (Bool) -> Void) {
        let id = point.id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? point.id
        request("/api/v1/devices/\(selectedDevicePath)/points/\(id)", method: "DELETE", body: nil) { [weak self] ok, message in
            self?.commandMessage = ok ? "\(point.name) 已删除" : message
            if ok { self?.fetchState() }
            completion(ok)
        }
    }

    private func request(_ path: String, method: String, body: [String: Any]?, completion: @escaping (Bool, String) -> Void) {
        var request = URLRequest(url: URL(string: "http://127.0.0.1:18082\(path)")!)
        request.httpMethod = method
        if let body {
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try? JSONSerialization.data(withJSONObject: body)
        }
        session.dataTask(with: request) { data, response, _ in
            let status = (response as? HTTPURLResponse)?.statusCode ?? 500
            var message = "操作失败"
            if let data, let json = try? JSONSerialization.jsonObject(with: data) as? [String: Any] {
                message = json["message"] as? String ?? json["error"] as? String ?? message
            }
            DispatchQueue.main.async { completion(status < 300, message) }
        }.resume()
    }

    private var selectedDevicePath: String {
        selectedDeviceID.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? selectedDeviceID
    }

    private func post(_ path: String, body: [String: Any], completion: @escaping (Bool) -> Void) {
        var request = URLRequest(url: URL(string: "http://127.0.0.1:18082\(path)")!)
        request.httpMethod = "POST"
        request.setValue("application/json", forHTTPHeaderField: "Content-Type")
        request.httpBody = try? JSONSerialization.data(withJSONObject: body)
        session.dataTask(with: request) { _, response, _ in
            let ok = ((response as? HTTPURLResponse)?.statusCode ?? 500) < 300
            DispatchQueue.main.async { completion(ok) }
        }.resume()
    }
}

struct ContentView: View {
    @StateObject private var model = SimulatorModel()
    @State private var page: Page? = .overview
    @State private var creatingDevice = false

    var body: some View {
        NavigationSplitView {
            List(selection: $page) {
                Section("设备") {
                    Picker("当前设备", selection: Binding(get: { model.selectedDeviceID }, set: model.selectDevice)) {
                        if model.devices.isEmpty { Text("正在加载…").tag(model.selectedDeviceID) }
                        ForEach(model.devices) { device in
                            Text("\(device.name) · \(device.protocolName)").tag(device.id)
                        }
                    }
                    .pickerStyle(.menu)
                    Button { creatingDevice = true } label: { Label("新建设备", systemImage: "plus") }
                }
                Section("通用工具") {
                    ForEach([Page.overview, .points, .pointConfig, .controls]) { item in
                        Label(item.rawValue, systemImage: item.icon).tag(item)
                    }
                }
                Section("协议输出") {
                    ForEach([Page.modbus, .s7, .opcua, .mqtt, .http, .iec61850]) { item in
                        Label(item.rawValue, systemImage: item.icon).tag(item)
                    }
                }
                Section("诊断") {
                    Label(Page.logs.rawValue, systemImage: Page.logs.icon).tag(Page.logs)
                }
            }
            .navigationTitle("工业协议模拟器")
            .navigationSplitViewColumnWidth(min: 180, ideal: 210)
        } detail: {
            switch page ?? .overview {
            case .overview: OverviewView(model: model)
            case .points: PointsView(model: model)
            case .pointConfig: PointConfigView(model: model)
            case .controls: ControlsView(model: model)
            case .modbus, .s7, .opcua, .mqtt, .http, .iec61850:
                ProtocolOutputView(model: model, kind: (page ?? .modbus).protocolKind ?? .modbus)
                    .id("\((page ?? .modbus).rawValue):\(model.selectedDeviceID)")
            case .logs: LogsView(model: model)
            }
        }
        .sheet(isPresented: $creatingDevice) { NewDeviceView(model: model) }
        .toolbar {
            ToolbarItemGroup {
                Label(model.statusText, systemImage: model.connected ? "checkmark.circle.fill" : "circle.dotted")
                    .foregroundStyle(model.connected ? .green : .secondary)
                Button(model.running ? "停止" : "启动") { model.running ? model.stop() : model.start() }
                    .keyboardShortcut("r", modifiers: [.command])
            }
        }
        .onAppear { model.start() }
        .onReceive(NotificationCenter.default.publisher(for: NSApplication.willTerminateNotification)) { _ in model.stop() }
    }
}

struct NewDeviceView: View {
    @ObservedObject var model: SimulatorModel
    @Environment(\.dismiss) private var dismiss
    @State private var draft = DeviceDraft()
    @State private var message = ""
    @State private var saving = false

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            Text("新建设备").font(.title2.bold())
            Text("自定义设备保存到本地 SQLite，模拟器重启后自动恢复。")
                .font(.caption).foregroundStyle(.secondary)
            Text("协议和端点仅作为映射元数据；自定义设备实际通过本机 HTTP REST API 读写。")
                .font(.caption).foregroundStyle(.secondary)
            Form {
                TextField("设备 ID", text: $draft.id, prompt: Text("custom-device-01"))
                TextField("设备名称", text: $draft.name, prompt: Text("自定义设备"))
                Picker("主要协议（元数据）", selection: $draft.protocolName) {
                    Text("virtual").tag("virtual")
                    Text("HTTP / REST").tag("http")
                    Text("MQTT").tag("mqtt")
                    Text("Modbus TCP").tag("modbus")
                    Text("Siemens S7").tag("s7")
                    Text("OPC UA").tag("opcua")
                }
                TextField("说明", text: $draft.description)
                TextField("端点（元数据）", text: $draft.endpoint, prompt: Text("tcp://127.0.0.1:1502"))
            }
            .formStyle(.grouped)
            if !message.isEmpty { Text(message).font(.caption).foregroundStyle(.red) }
            HStack {
                Spacer()
                Button("取消") { dismiss() }
                Button("创建") {
                    saving = true
                    model.createDevice(draft) { ok, result in
                        saving = false
                        if ok { dismiss() } else { message = result }
                    }
                }
                .buttonStyle(.borderedProminent)
                .disabled(saving || draft.id.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || draft.name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(24)
        .frame(width: 520, height: 400)
    }
}

struct OverviewView: View {
    @ObservedObject var model: SimulatorModel
    @State private var selectedScenario = 0
    private let metrics = ["m_001t", "m_002t", "m_001p", "m_002p", "m_003q", "m_003qc"]
    private var cards: [PointRow] {
        model.selectedDeviceID == "heating-station"
            ? metrics.compactMap { id in model.points.first { $0.id == id } }
            : Array(model.points.prefix(6))
    }

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                HStack {
                    VStack(alignment: .leading, spacing: 5) {
                        Text(model.deviceName).font(.largeTitle.bold())
                        Text("本机运行 · 数据每 2 秒刷新").foregroundStyle(.secondary)
                    }
                    Spacer()
                    Picker("场景", selection: $selectedScenario) {
                        Text("正常运行").tag(0); Text("高负载与噪声").tag(1)
                        Text("网络故障").tag(2); Text("数据停滞").tag(3)
                    }.frame(width: 190)
                    Button("应用") { model.applyScenario(selectedScenario) }
                }
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 14), count: 3), spacing: 14) {
                    ForEach(cards) { MetricCard(point: $0) }
                }
                if model.selectedDeviceID == "heating-station" {
                    GroupBox("快速连接") {
                        Grid(alignment: .leading, horizontalSpacing: 30, verticalSpacing: 10) {
                            endpoint("Modbus TCP", "127.0.0.1:1502 · Unit 1")
                            endpoint("S7comm", "127.0.0.1:1102 · Rack 0 / Slot 1")
                            endpoint("OPC UA", "opc.tcp://127.0.0.1:4840")
                        }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
                    }
                } else if let device = model.devices.first(where: { $0.id == model.selectedDeviceID }) {
                    GroupBox("设备连接") {
                        Grid(alignment: .leading, horizontalSpacing: 30, verticalSpacing: 10) {
                            endpoint("协议类型", device.protocolName)
                            endpoint("HTTP REST", "http://127.0.0.1:18082/api/v1/devices/\(device.id)")
                            if !device.endpoint.isEmpty && !device.endpoint.hasPrefix("http://127.0.0.1:18082/api/v1/devices/") {
                                endpoint("配置端点", device.endpoint)
                            }
                            if !device.description.isEmpty { endpoint("说明", device.description) }
                        }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                if !model.commandMessage.isEmpty { Text(model.commandMessage).foregroundStyle(.secondary) }
            }.padding(26)
        }
    }

    private func endpoint(_ name: String, _ value: String) -> some View {
        GridRow { Text(name).fontWeight(.semibold); Text(value).font(.system(.body, design: .monospaced)).textSelection(.enabled) }
    }
}

struct MetricCard: View {
    let point: PointRow
    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text(point.name).foregroundStyle(.secondary)
            HStack(alignment: .firstTextBaseline, spacing: 5) {
                Text(point.value).font(.system(size: 27, weight: .semibold, design: .rounded))
                Text(point.unit).foregroundStyle(.secondary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading).padding(16)
        .background(.quaternary.opacity(0.45), in: RoundedRectangle(cornerRadius: 12))
    }
}

struct PointsView: View {
    @ObservedObject var model: SimulatorModel
    @State private var search = ""
    private var rows: [PointRow] {
        search.isEmpty ? model.points : model.points.filter { $0.name.localizedCaseInsensitiveContains(search) || $0.id.localizedCaseInsensitiveContains(search) || $0.category.localizedCaseInsensitiveContains(search) }
    }
    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack { Text("实时测点").font(.title.bold()); Spacer(); Text("\(rows.count) 个").foregroundStyle(.secondary) }
            Table(rows) {
                TableColumn("测点") { Text($0.name) }.width(min: 150, ideal: 210)
                TableColumn("标识") { Text($0.id).font(.system(.body, design: .monospaced)) }.width(min: 110, ideal: 150)
                TableColumn("分类", value: \.category).width(100)
                TableColumn("当前值") { Text("\($0.value) \($0.unit)").fontWeight(.medium) }.width(min: 100, ideal: 130)
                TableColumn("质量") { point in Label(point.quality, systemImage: point.quality == "good" ? "checkmark.circle.fill" : "exclamationmark.triangle.fill").foregroundStyle(point.quality == "good" ? .green : .orange) }.width(100)
            }
            .searchable(text: $search, prompt: "搜索名称、标识或分类")
        }.padding(22)
    }
}

struct PointConfigView: View {
    @ObservedObject var model: SimulatorModel
    @State private var search = ""
    @State private var selectedID: String?
    @State private var draft = PointDraft()
    @State private var confirmDelete = false
    private var rows: [PointRow] {
        let sorted = model.points.sorted { $0.name.localizedCompare($1.name) == .orderedAscending }
        return search.isEmpty ? sorted : sorted.filter { $0.name.localizedCaseInsensitiveContains(search) || $0.id.localizedCaseInsensitiveContains(search) }
    }
    private var selectedPoint: PointRow? { model.points.first { $0.id == selectedID } }

    var body: some View {
        HSplitView {
            VStack(spacing: 10) {
                HStack {
                    Text("点位").font(.title2.bold())
                    Spacer()
                    Button { selectedID = nil; draft = PointDraft() } label: { Label("新增", systemImage: "plus") }
                }
                TextField("搜索点位", text: $search).textFieldStyle(.roundedBorder)
                List(rows, selection: $selectedID) { point in
                    VStack(alignment: .leading, spacing: 3) {
                        HStack { Text(point.name); if point.custom { Text("自定义").font(.caption2).foregroundStyle(.blue) } }
                        Text(point.id).font(.system(.caption, design: .monospaced)).foregroundStyle(.secondary)
                    }.tag(point.id)
                }
            }
            .padding(18).frame(minWidth: 250, idealWidth: 290, maxWidth: 340)

            ScrollView {
                VStack(alignment: .leading, spacing: 18) {
                    HStack {
                        VStack(alignment: .leading, spacing: 3) {
                            Text(selectedID == nil ? "新增点位" : "编辑点位").font(.title.bold())
                            Text(selectedID == nil
                                 ? "创建后保存到本地 SQLite，模拟器重启后自动恢复。"
                                 : "修改名称、范围、读写属性和协议地址。")
                                .foregroundStyle(.secondary)
                        }
                        Spacer()
                        Button("保存") {
                            let createdID = draft.id
                            model.savePoint(draft, isNew: selectedID == nil) { ok in
                                if ok && selectedID == nil { DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) { selectedID = createdID } }
                            }
                        }.buttonStyle(.borderedProminent)
                        Button("重启模拟器") { model.restart() }
                        Button("删除", role: .destructive) { confirmDelete = true }
                            .disabled(selectedPoint?.custom != true)
                    }

                    GroupBox("基本信息") {
                        Grid(alignment: .leading, horizontalSpacing: 14, verticalSpacing: 12) {
                            field("点位标识", placeholder: "temperature_1", text: $draft.id, disabled: selectedID != nil)
                            field("显示名称", placeholder: "供水温度", text: $draft.name)
                            field("分类", placeholder: "温度", text: $draft.category)
                            GridRow {
                                Text("数据类型").frame(width: 88, alignment: .trailing)
                                Picker("", selection: $draft.type) {
                                    Text("浮点数").tag("float"); Text("整数").tag("integer")
                                    Text("布尔值").tag("boolean"); Text("字符串").tag("string")
                                }.labelsHidden().disabled(selectedID != nil && selectedPoint?.custom != true)
                            }
                            field("当前/初始值", placeholder: "0", text: $draft.value)
                            field("单位", placeholder: "℃、MPa、Hz", text: $draft.unit)
                            if draft.type == "float" || draft.type == "integer" {
                                GridRow {
                                    Text("数值范围").frame(width: 88, alignment: .trailing)
                                    HStack { TextField("最小值", text: $draft.minimum); Text("—"); TextField("最大值", text: $draft.maximum) }
                                }
                            }
                            GridRow {
                                Text("属性").frame(width: 88, alignment: .trailing)
                                HStack(spacing: 22) { Toggle("允许写入", isOn: $draft.writable); Toggle("自动变化", isOn: $draft.auto) }
                            }
                        }.padding(10).frame(maxWidth: .infinity, alignment: .leading)
                    }

                    GroupBox("协议地址") {
                        VStack(alignment: .leading, spacing: 10) {
                            modbusAddressEditor
                            Divider()
                            addressField("S7comm", placeholder: "DB1.DBD84 / REAL", text: $draft.s7)
                            addressField("OPC UA", placeholder: "ns=2;s=temperature_1", text: $draft.opcua)
                            addressField("MQTT", placeholder: "telemetry.temperature_1", text: $draft.mqtt)
                            addressField("HTTP", placeholder: "telemetry.temperature_1", text: $draft.http)
                            if !draft.iec61850.isEmpty {
                                addressField("IEC 61850", placeholder: "ObjectReference", text: $draft.iec61850).disabled(true)
                            }
                            Text("S7：DB1.DBD 字节偏移。新增 OPC UA 点位后请重启模拟器。")
                                .font(.caption).foregroundStyle(.secondary)
                        }.padding(10)
                    }
                    if !model.commandMessage.isEmpty { Text(model.commandMessage).foregroundStyle(.secondary) }
                }.padding(24)
            }.frame(minWidth: 560)
        }
        .onChange(of: selectedID) { id in
            if let id, let point = model.points.first(where: { $0.id == id }) { draft = PointDraft(point) }
        }
        .onChange(of: model.selectedDeviceID) { _ in selectedID = nil; draft = PointDraft() }
        .onChange(of: draft.type) { type in
            if let area = ModbusArea(rawValue: draft.modbusArea), !area.supports(pointType: type) {
                draft.modbusArea = ""
                draft.originalModbus = ""
            }
        }
        .alert("删除自定义点位？", isPresented: $confirmDelete) {
            Button("删除", role: .destructive) {
                if let point = selectedPoint { model.deletePoint(point) { ok in if ok { selectedID = nil; draft = PointDraft() } } }
            }
            Button("取消", role: .cancel) {}
        } message: { Text("删除后协议客户端将无法再读取该点位。") }
    }

    private func field(_ title: String, placeholder: String, text: Binding<String>, disabled: Bool = false) -> some View {
        GridRow { Text(title).frame(width: 88, alignment: .trailing); TextField(placeholder, text: text).disabled(disabled) }
    }

    private func addressField(_ title: String, placeholder: String, text: Binding<String>) -> some View {
        HStack { Text(title).frame(width: 76, alignment: .trailing); TextField(placeholder, text: text).font(.system(.body, design: .monospaced)) }
    }

    private var modbusAreaBinding: Binding<String> {
        Binding(get: { draft.modbusArea }, set: {
            draft.modbusArea = $0
            draft.originalModbus = ""
            if draft.modbusOffset.isEmpty { draft.modbusOffset = "0" }
            if draft.modbusScale.isEmpty { draft.modbusScale = "1" }
            if ModbusArea(rawValue: $0)?.supportsScale == false { draft.modbusScale = "1" }
        })
    }

    @ViewBuilder private var modbusAddressEditor: some View {
        HStack(alignment: .top) {
            Text("Modbus").frame(width: 76, alignment: .trailing).padding(.top, 5)
            VStack(alignment: .leading, spacing: 8) {
                Picker("数据区", selection: modbusAreaBinding) {
                    Text("未配置").tag("")
                    ForEach(ModbusArea.allCases.filter { $0.supports(pointType: draft.type) }) { Text($0.title).tag($0.rawValue) }
                }.labelsHidden().frame(maxWidth: 330)
                if let area = ModbusArea(rawValue: draft.modbusArea) {
                    HStack {
                        TextField("零基偏移 0…65535", text: $draft.modbusOffset)
                            .font(.system(.body, design: .monospaced)).frame(width: 150)
                        Text("逻辑地址 \(String(format: "%05d", area.logicalBase + Int(UInt16(draft.modbusOffset) ?? 0)))")
                            .font(.system(.caption, design: .monospaced)).foregroundStyle(.secondary)
                        if area.supportsScale {
                            Text("缩放")
                            TextField("1", text: $draft.modbusScale)
                                .font(.system(.body, design: .monospaced)).frame(width: 80)
                        }
                    }
                    Text(area.functions).font(.caption).foregroundStyle(.secondary)
                    Text(area.supportsWrite
                         ? (draft.writable ? "当前点位允许 Modbus 写入。" : "当前点位未勾选“允许写入”，Modbus 写功能码会被拒绝。")
                         : "该数据区协议只读；点位的“允许写入”仅影响其他协议。")
                        .font(.caption).foregroundStyle(area.supportsWrite && draft.writable ? .green : .orange)
                } else if !draft.originalModbus.isEmpty {
                    Text("现有地址将原样保留：\(draft.originalModbus)")
                        .font(.caption).foregroundStyle(.secondary)
                } else {
                    Text(draft.type == "string" ? "字符串点位不支持 Modbus 映射。" : "选择与数据类型匹配的数据区，再配置零基偏移。")
                        .font(.caption).foregroundStyle(.secondary)
                }
            }
        }
    }
}

struct ControlsView: View {
    @ObservedObject var model: SimulatorModel
    @State private var selectedID = ""
    @State private var value = ""
    private var writable: [PointRow] { model.points.filter(\.writable) }
    private var selected: PointRow? { writable.first { $0.id == selectedID } ?? writable.first }

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            Text("控制命令").font(.title.bold())
            Text("选择可写测点并发送新值，修改会立即反映到各协议。") .foregroundStyle(.secondary)
            Form {
                Picker("控制点", selection: $selectedID) {
                    ForEach(writable) { Text("\($0.name)  [\($0.id)]").tag($0.id) }
                }
                TextField("目标值", text: $value)
                if let point = selected { LabeledContent("当前值", value: "\(point.value) \(point.unit)") }
            }.formStyle(.grouped).frame(maxWidth: 620)
            HStack {
                Button("发送命令") { if let point = selected { model.writePoint(point, text: value) } }.buttonStyle(.borderedProminent).disabled(selected == nil || value.isEmpty)
                Text(model.commandMessage).foregroundStyle(.secondary)
            }
            Spacer()
        }
        .padding(26)
        .onAppear { if selectedID.isEmpty { selectedID = writable.first?.id ?? "" } }
        .onChange(of: writable.count) { _ in if selectedID.isEmpty { selectedID = writable.first?.id ?? "" } }
        .onChange(of: model.selectedDeviceID) { _ in selectedID = writable.first?.id ?? ""; value = "" }
    }
}

struct ProtocolOutputView: View {
    @ObservedObject var model: SimulatorModel
    let kind: ProtocolKind
    @State private var search = ""
    @State private var exportMessage = ""

    private var endpoint: String {
        guard model.selectedDeviceID != "heating-station" else { return kind.endpoint(mqttBroker: model.mqttBroker) }
        return "http://127.0.0.1:18082/api/v1/devices/\(model.selectedDeviceID)"
    }
    private var endpointNote: String {
        if model.selectedDeviceID == "heating-station" { return kind.endpointNote }
        if kind == .http { return "当前设备通过通用 HTTP REST 资源实际读写。" }
        return "当前设备通过 HTTP REST API 读写；本页协议地址仅作为映射元数据。"
    }

    private var protocolRows: [PointRow] {
        model.points.filter { point in
            let address = point.address[kind.addressKey]?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return !address.isEmpty && address != "通过 OPC UA / HTTP / MQTT 暴露"
        }.sorted { $0.id.localizedCompare($1.id) == .orderedAscending }
    }

    private var rows: [PointRow] {
        guard !search.isEmpty else { return protocolRows }
        return protocolRows.filter { point in
            [point.id, point.name, point.category, point.address[kind.addressKey] ?? ""]
                .contains { $0.localizedCaseInsensitiveContains(search) }
        }
    }

    private var nativeHeaders: (primary: String, secondary: String, access: String) {
        ProtocolNativeMapping.headers(for: kind)
    }

    private func nativeMapping(for point: PointRow) -> ProtocolNativeMapping {
        ProtocolNativeMapping.make(kind: kind, point: point, deviceID: model.selectedDeviceID)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .top) {
                VStack(alignment: .leading, spacing: 4) {
                    Text(kind.title).font(.title.bold())
                    Text("当前协议共 \(protocolRows.count) 个点位；原生字段由点位地址只读拆分，在“点位配置”中修改。")
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button { exportCSV() } label: { Label("导出 CSV", systemImage: "square.and.arrow.up") }
                    .disabled(protocolRows.isEmpty)
            }
            GroupBox("连接参数") {
                Grid(alignment: .leading, horizontalSpacing: 18, verticalSpacing: 7) {
                    GridRow {
                        Text("端点")
                        Text(endpoint)
                            .font(.system(.body, design: .monospaced)).textSelection(.enabled)
                    }
                    GridRow { Text("说明"); Text(endpointNote).foregroundStyle(.secondary) }
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
            }
            protocolConfiguration
            Table(rows) {
                TableColumn("点位") { point in
                    VStack(alignment: .leading, spacing: 2) {
                        Text(point.name).fontWeight(.medium)
                        Text("\(point.id) · \(point.category)").font(.system(.caption, design: .monospaced)).foregroundStyle(.secondary)
                    }
                }.width(min: 150, ideal: 190)
                TableColumn(nativeHeaders.primary) { point in
                    Text(nativeMapping(for: point).primary).font(.system(.caption, design: .monospaced)).textSelection(.enabled)
                }.width(min: 115, ideal: 155)
                TableColumn(nativeHeaders.secondary) { point in
                    Text(nativeMapping(for: point).secondary).font(.system(.caption, design: .monospaced)).textSelection(.enabled)
                }.width(min: 180, ideal: 250)
                TableColumn("当前值 / 类型") { point in
                    VStack(alignment: .leading, spacing: 2) {
                        Text("\(point.value) \(point.unit)").fontWeight(.medium)
                        Text(point.type).font(.caption).foregroundStyle(.secondary)
                    }
                }.width(min: 95, ideal: 120)
                TableColumn(nativeHeaders.access) { point in Text(nativeMapping(for: point).access).foregroundStyle(.secondary) }
                    .width(min: 135, ideal: 175)
                TableColumn("质量") { point in
                    Label(point.quality, systemImage: point.quality == "good" ? "checkmark.circle.fill" : "exclamationmark.triangle.fill")
                        .foregroundStyle(point.quality == "good" ? .green : .orange)
                }.width(90)
            }
            .searchable(text: $search, prompt: "搜索当前协议点位或地址")
            if !exportMessage.isEmpty { Text(exportMessage).font(.caption).foregroundStyle(.secondary) }
        }.padding(22)
    }

    @ViewBuilder private var protocolConfiguration: some View {
        if model.selectedDeviceID != "heating-station" && kind != .http {
            GroupBox("\(kind.title) 映射（只读）") {
                Text("当前设备未暴露 \(kind.title) 原始服务；下表按该协议的原生字段展示配置元数据，实际读写请使用上方 HTTP REST 端点。")
                    .foregroundStyle(.secondary).padding(8).frame(maxWidth: .infinity, alignment: .leading)
            }
        } else {
            switch kind {
        case .modbus:
            GroupBox("Modbus 数据区与功能码") {
                Grid(alignment: .leading, horizontalSpacing: 24, verticalSpacing: 6) {
                    GridRow { Text("数据区").fontWeight(.semibold); Text("读取").fontWeight(.semibold); Text("写入").fontWeight(.semibold) }
                    GridRow { Text("Coil"); Text("FC01"); Text("FC05 / FC15") }
                    GridRow { Text("Discrete Input"); Text("FC02"); Text("—") }
                    GridRow { Text("Holding Register"); Text("FC03"); Text("FC06 / FC16") }
                    GridRow { Text("Input Register"); Text("FC04"); Text("—") }
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
            }
        case .s7:
            GroupBox("S7 数据块配置（只读）") {
                Grid(alignment: .leading, horizontalSpacing: 22, verticalSpacing: 6) {
                    GridRow { Text("连接").fontWeight(.semibold); Text("Rack 0 · Slot 1") }
                    GridRow { Text("区域").fontWeight(.semibold); Text("DB1 · DBD（REAL）/ DBX（BOOL）") }
                    GridRow { Text("地址格式").fontWeight(.semibold); Text("DB1.DBD<字节偏移> / REAL · DB1.DBX<字节>.<位> / BOOL") }
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
            }
        case .opcua:
            GroupBox("OPC UA 节点配置（只读）") {
                Grid(alignment: .leading, horizontalSpacing: 22, verticalSpacing: 6) {
                    GridRow { Text("Namespace").fontWeight(.semibold); Text("2") }
                    GridRow { Text("Identifier").fontWeight(.semibold); Text("String") }
                    GridRow { Text("NodeId 规则").fontWeight(.semibold); Text("ns=2;s=<点位标识>") }
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
            }
        case .mqtt:
            if model.selectedDeviceID == "heating-station" {
                GroupBox("MQTT Broker 与 Topic") {
                    VStack(alignment: .leading, spacing: 9) {
                        HStack {
                            TextField("tcp://127.0.0.1:1883", text: $model.mqttBroker)
                                .textFieldStyle(.roundedBorder)
                                .font(.system(.body, design: .monospaced))
                            Button("保存并重启") { model.saveMQTTBroker() }
                                .buttonStyle(.borderedProminent)
                        }
                        HStack {
                            Text("格式：tcp://主机:端口 或 mqtt://主机:端口").foregroundStyle(.secondary)
                            Spacer()
                            if !model.mqttMessage.isEmpty { Text(model.mqttMessage).foregroundStyle(.secondary) }
                        }.font(.caption)
                        Divider()
                        Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 6) {
                            GridRow { Text("发布 Topic"); Text("simulator/heating-station/telemetry").font(.system(.caption, design: .monospaced)) }
                            GridRow { Text("命令 Topic"); Text("simulator/heating-station/command").font(.system(.caption, design: .monospaced)) }
                            GridRow { Text("点位字段"); Text("telemetry.<字段> / command.<字段>（由点位映射只读派生）").foregroundStyle(.secondary) }
                        }
                    }.padding(8)
                }
            } else {
                GroupBox("MQTT 映射（只读）") {
                    Text("该设备未接入全局 MQTT Broker；Topic 字段仅作为映射元数据，实际通过上方 HTTP REST 端点读写。")
                        .foregroundStyle(.secondary).padding(8).frame(maxWidth: .infinity, alignment: .leading)
                }
            }
        case .http:
            GroupBox("Web 管理端") {
                HStack(alignment: .center, spacing: 18) {
                    Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 7) {
                        GridRow { Text("地址"); Text("http://127.0.0.1:18082").font(.system(.body, design: .monospaced)).textSelection(.enabled) }
                        GridRow { Text("账号"); Text(model.webUsername).font(.system(.body, design: .monospaced)).textSelection(.enabled) }
                        GridRow { Text("临时密码"); Text(model.webPassword).font(.system(.caption, design: .monospaced)).textSelection(.enabled) }
                        GridRow {
                            Text("遥测资源")
                            Text(model.selectedDeviceID == "heating-station" ? "GET /api/v1/http-device/telemetry" : "GET /api/v1/devices/\(model.selectedDeviceID)")
                                .font(.system(.caption, design: .monospaced)).textSelection(.enabled)
                        }
                        GridRow {
                            Text("控制资源")
                            Text(model.selectedDeviceID == "heating-station" ? "POST /api/v1/http-device/control" : "POST /api/v1/devices/\(model.selectedDeviceID)/points/<点位标识>")
                                .font(.system(.caption, design: .monospaced)).textSelection(.enabled)
                        }
                    }
                    Spacer()
                    Button("打开 Web 管理端") { model.openWebConsole() }
                        .disabled(!model.running)
                }.padding(8)
            }
        case .iec61850:
            GroupBox("IEC 61850 对象模型（只读）") {
                Grid(alignment: .leading, horizontalSpacing: 22, verticalSpacing: 6) {
                    GridRow { Text("Domain").fontWeight(.semibold); Text("HeatStationIEDLD0") }
                    GridRow { Text("逻辑节点").fontWeight(.semibold); Text("GGIO1") }
                    GridRow { Text("对象引用").fontWeight(.semibold); Text("<Domain>/GGIO1.<DataObject>.mag.f") }
                    GridRow { Text("功能约束").fontWeight(.semibold); Text("MX · 只读") }
                    GridRow { Text("运行环境").fontWeight(.semibold); Text("MMS 服务在 Linux + libIEC61850 构建中启用。") }
                }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
            }
            }
        }
    }

    private func exportCSV() {
        let panel = NSSavePanel()
        panel.title = "导出 \(kind.title) 点位"
        panel.nameFieldStringValue = "\(model.selectedDeviceID)-\(kind.rawValue)-points.csv"
        panel.allowedContentTypes = [.commaSeparatedText]
        panel.canCreateDirectories = true
        panel.begin { response in
            guard response == .OK, let url = panel.url else { return }
            do {
                try ProtocolPointCSV.make(kind: kind, points: protocolRows, deviceID: model.selectedDeviceID)
                    .write(to: url, atomically: true, encoding: .utf8)
                exportMessage = "已导出 \(protocolRows.count) 个点位：\(url.lastPathComponent)"
            } catch {
                exportMessage = "导出失败：\(error.localizedDescription)"
            }
        }
    }
}

struct LogsView: View {
    @ObservedObject var model: SimulatorModel
    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack { Text("运行日志").font(.title.bold()); Spacer(); Button("清空") { model.logs.removeAll() } }
            ScrollView([.horizontal, .vertical]) {
                Text(model.logs.joined(separator: "\n")).font(.system(size: 12, design: .monospaced)).textSelection(.enabled).frame(maxWidth: .infinity, alignment: .leading)
            }.padding(12).background(.black.opacity(0.86), in: RoundedRectangle(cornerRadius: 10)).foregroundStyle(.white.opacity(0.88))
        }.padding(22)
    }
}

@main
struct SimulatorApp: App {
    var body: some Scene {
        WindowGroup { ContentView().frame(minWidth: 920, minHeight: 620) }
            .windowStyle(.titleBar)
            .defaultSize(width: 1100, height: 720)
    }
}

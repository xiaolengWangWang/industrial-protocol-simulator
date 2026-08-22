import SwiftUI
import AppKit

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
    var modbus = ""
    var s7 = ""
    var opcua = ""
    var mqtt = ""
    var http = ""
    var custom = true

    init() {}
    init(_ point: PointRow) {
        id = point.id; name = point.name; category = point.category; type = point.type
        value = point.value; unit = point.unit; writable = point.writable; auto = point.auto
        minimum = point.minimum.map { String(format: "%g", $0) } ?? ""
        maximum = point.maximum.map { String(format: "%g", $0) } ?? ""
        modbus = point.address["modbus"] ?? ""; s7 = point.address["s7"] ?? ""
        opcua = point.address["opcua"] ?? ""; mqtt = point.address["mqtt"] ?? ""
        http = point.address["http"] ?? ""; custom = point.custom
    }
}

struct ProtocolRow: Identifiable {
    let name: String
    let endpoint: String
    let note: String
    let local: Bool
    var id: String { name }
}

enum Page: String, CaseIterable, Identifiable {
    case overview = "运行概览"
    case points = "实时测点"
    case pointConfig = "点位配置"
    case controls = "控制命令"
    case protocols = "协议连接"
    case logs = "运行日志"
    var id: String { rawValue }
    var icon: String {
        switch self {
        case .overview: "gauge.with.dots.needle.67percent"
        case .points: "tablecells"
        case .pointConfig: "square.and.pencil"
        case .controls: "slider.horizontal.3"
        case .protocols: "network"
        case .logs: "text.alignleft"
        }
    }
}

final class SimulatorModel: ObservableObject {
    @Published var running = false
    @Published var connected = false
    @Published var statusText = "准备启动"
    @Published var deviceName = "一号热力站"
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
    private let session = URLSession(configuration: .ephemeral)
    private let localSessionSecret = UUID().uuidString + UUID().uuidString
    private let scenarios = ["normal", "high-load", "network-fault", "stale-data"]

    init() {
        mqttBroker = UserDefaults.standard.string(forKey: "mqttBroker") ?? "tcp://127.0.0.1:1883"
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
                  let devices = root["devices"] as? [[String: Any]], let device = devices.first,
                  let rawPoints = device["points"] as? [[String: Any]] else { return }
            let parsed = rawPoints.map { point in
                let rawAddress = point["address"] as? [String: Any] ?? [:]
                let address = rawAddress.reduce(into: [String: String]()) { result, item in
                    if let value = item.value as? String { result[item.key] = value }
                }
                return PointRow(
                    id: point["id"] as? String ?? "",
                    name: point["name"] as? String ?? "未命名",
                    category: point["category"] as? String ?? "其他",
                    type: point["type"] as? String ?? "",
                    value: Self.format(point["value"]),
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
            DispatchQueue.main.async {
                self?.points = parsed
                self?.deviceName = device["name"] as? String ?? "模拟设备"
                self?.scenario = root["scenario"] as? String ?? "normal"
                self?.connected = true
                self?.statusText = "运行中"
            }
        }.resume()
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
        post("/api/v1/devices/heating-station/points/\(id)", body: ["value": value]) { [weak self] ok in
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
        var address = [String: String]()
        for (key, raw) in ["modbus": draft.modbus, "s7": draft.s7, "opcua": draft.opcua, "mqtt": draft.mqtt, "http": draft.http] {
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
        request(isNew ? "/api/v1/devices/heating-station/points" : "/api/v1/devices/heating-station/points/\(encodedID)", method: isNew ? "POST" : "PUT", body: body) { [weak self] ok, message in
            self?.commandMessage = ok ? "\(name) 已保存" : message
            if ok { self?.fetchState() }
            completion(ok)
        }
    }

    func deletePoint(_ point: PointRow, completion: @escaping (Bool) -> Void) {
        let id = point.id.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed) ?? point.id
        request("/api/v1/devices/heating-station/points/\(id)", method: "DELETE", body: nil) { [weak self] ok, message in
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

    var body: some View {
        NavigationSplitView {
            List(Page.allCases, selection: $page) { item in
                Label(item.rawValue, systemImage: item.icon).tag(item)
            }
            .navigationTitle("工业协议模拟器")
            .navigationSplitViewColumnWidth(min: 180, ideal: 210)
        } detail: {
            switch page ?? .overview {
            case .overview: OverviewView(model: model)
            case .points: PointsView(model: model)
            case .pointConfig: PointConfigView(model: model)
            case .controls: ControlsView(model: model)
            case .protocols: ProtocolsView(model: model)
            case .logs: LogsView(model: model)
            }
        }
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

struct OverviewView: View {
    @ObservedObject var model: SimulatorModel
    @State private var selectedScenario = 0
    private let metrics = ["m_001t", "m_002t", "m_001p", "m_002p", "m_003q", "m_003qc"]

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
                    ForEach(metrics, id: \.self) { id in
                        if let point = model.points.first(where: { $0.id == id }) { MetricCard(point: point) }
                    }
                }
                GroupBox("快速连接") {
                    Grid(alignment: .leading, horizontalSpacing: 30, verticalSpacing: 10) {
                        endpoint("Modbus TCP", "127.0.0.1:1502 · Unit 1")
                        endpoint("S7comm", "127.0.0.1:1102 · Rack 0 / Slot 1")
                        endpoint("OPC UA", "opc.tcp://127.0.0.1:4840")
                    }.padding(8).frame(maxWidth: .infinity, alignment: .leading)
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
                            Text(selectedID == nil ? "创建后立即加入模拟器，并在重启后保留。" : "修改名称、范围、读写属性和协议地址。")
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
                            addressField("Modbus", placeholder: "IR16 ×0.1 或 HR6 ×0.1", text: $draft.modbus)
                            addressField("S7comm", placeholder: "DB1.DBD84 / REAL", text: $draft.s7)
                            addressField("OPC UA", placeholder: "ns=2;s=temperature_1", text: $draft.opcua)
                            addressField("MQTT", placeholder: "telemetry.temperature_1", text: $draft.mqtt)
                            addressField("HTTP", placeholder: "telemetry.temperature_1", text: $draft.http)
                            Text("Modbus：IR/HR/Coil/DI；S7：DB1.DBD 字节偏移。新增 OPC UA 点位后请重启模拟器。")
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
    }
}

struct ProtocolsView: View {
    @ObservedObject var model: SimulatorModel
    private var rows: [ProtocolRow] {[
        ProtocolRow(name: "Modbus TCP", endpoint: "127.0.0.1:1502", note: "Unit ID 1", local: true),
        ProtocolRow(name: "S7comm", endpoint: "127.0.0.1:1102", note: "Rack 0 · Slot 1 · DB1", local: true),
        ProtocolRow(name: "OPC UA", endpoint: "opc.tcp://127.0.0.1:4840", note: "Namespace 2", local: true),
        ProtocolRow(name: "HTTP / Web", endpoint: "http://127.0.0.1:18082", note: "浏览器管理端", local: true),
        ProtocolRow(name: "MQTT", endpoint: model.mqttBroker, note: "外部 Broker", local: false),
        ProtocolRow(name: "IEC 61850 MMS", endpoint: "Linux 构建时配置", note: "macOS 本地不启用", local: false)
    ]}
    var body: some View {
        VStack(alignment: .leading, spacing: 16) {
            Text("协议连接").font(.title.bold())
            Text("服务只监听本机回环地址，不对局域网暴露。端点可直接复制到测试客户端。") .foregroundStyle(.secondary)
            GroupBox("MQTT Broker 配置") {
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
                }.padding(8)
            }
            GroupBox("Web 管理端") {
                HStack(alignment: .center, spacing: 18) {
                    Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 7) {
                        GridRow { Text("地址"); Text("http://127.0.0.1:18082").font(.system(.body, design: .monospaced)).textSelection(.enabled) }
                        GridRow { Text("账号"); Text(model.webUsername).font(.system(.body, design: .monospaced)).textSelection(.enabled) }
                        GridRow { Text("临时密码"); Text(model.webPassword).font(.system(.caption, design: .monospaced)).textSelection(.enabled) }
                    }
                    Spacer()
                    Button("打开 Web 管理端") { model.openWebConsole() }
                        .disabled(!model.running)
                }.padding(8)
            }
            Table(rows) {
                TableColumn("状态") { row in Circle().fill(row.local && model.running ? .green : .orange).frame(width: 9, height: 9) }.width(55)
                TableColumn("协议") { row in Text(row.name).fontWeight(.semibold) }.width(min: 120, ideal: 150)
                TableColumn("端点") { row in Text(row.endpoint).font(.system(.body, design: .monospaced)).textSelection(.enabled) }.width(min: 190, ideal: 250)
                TableColumn("说明") { row in Text(row.note).foregroundStyle(.secondary) }
            }
        }.padding(22)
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

# Industrial Protocol Simulator

通用工业协议模拟器。支持原生 macOS 桌面界面，以及可在 Windows、Linux 和 macOS 使用的 Web 管理端。

## 功能

- Modbus TCP、S7comm、OPC UA、MQTT、HTTP 和 IEC 61850 点位映射
- 实时点位、点位配置、控制命令、独立协议输出页和运行日志
- 可新增、编辑、删除自定义点位，配置会保存到本地文件
- 每个协议页可单独筛选并导出 CSV 点位表
- Modbus 点位按 Coil、Discrete Input、Input Register、Holding Register 配置偏移、缩放和功能码
- MQTT Broker 可在 macOS 桌面界面或配置文件中修改
- IEC 61850 MMS 源码支持 Linux + libIEC61850 构建；公开预编译包不包含 libIEC61850

## 下载

从 [Releases](../../releases) 选择对应文件：

| 系统 | 使用方式 | 文件 |
| --- | --- | --- |
| Windows x86_64 | Web | `IndustrialProtocolSimulator-Windows-x86_64.zip` |
| Linux x86_64 | Web | `IndustrialProtocolSimulator-Linux-x86_64.tar.gz` |
| macOS 13+ x86_64 | 原生桌面 + Web | `IndustrialProtocolSimulator-macOS-x86_64.zip` |

### Windows

解压后运行 `start.cmd`，终端会显示本次启动的临时账号和密码。浏览器打开 <http://127.0.0.1:18082>。

### Linux

```sh
tar -xzf IndustrialProtocolSimulator-Linux-x86_64.tar.gz
cd IndustrialProtocolSimulator-Linux-x86_64
./start.sh
```

终端会显示本次启动的临时账号和密码。浏览器打开 <http://127.0.0.1:18082>。

### macOS

解压后打开 `IndustrialProtocolSimulator.app`。桌面端会自动启动全部本地服务；在“HTTP / Web”页可打开 Web 管理端并查看本次启动凭据。

首次启动如果被 macOS 拦截，请在 Finder 中右键应用并选择“打开”。当前应用使用临时签名，未经过 Apple 公证。

## 默认端点

| 协议 | 地址 |
| --- | --- |
| Modbus TCP | `127.0.0.1:1502`，Unit ID 1 |
| S7comm | `127.0.0.1:1102`，Rack 0 / Slot 1 / DB1 |
| OPC UA | `opc.tcp://127.0.0.1:4840`，Namespace 2 |
| HTTP / Web | `http://127.0.0.1:18082` |
| MQTT | `tcp://127.0.0.1:1883` |
| IEC 61850 MMS | `127.0.0.1:8102`，Linux + libIEC61850 构建 |

## 从源码构建

Windows 和 Linux Web 包需要 Go 1.26+：

```sh
./scripts/build-web-releases.sh
```

macOS 包还需要 macOS 13+、Xcode Command Line Tools 和 Swift 6：

```sh
./scripts/build-macos.sh
```

产物写入 `dist/`。后端配置、API 和可选 IEC 61850 构建说明见 [backend/README.md](backend/README.md)。

## 安全说明

服务默认只监听 `127.0.0.1`。未设置 Web 凭据时，程序会为当前进程生成临时密码和会话密钥；MQTT 账号与密码只通过环境变量传入，不写入 Broker URL。

## 许可证

项目使用 [MIT](LICENSE) 许可证，第三方组件声明见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。

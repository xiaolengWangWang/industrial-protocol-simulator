# Heating Station Device Simulator

一个由 Go 实现的多设备、多协议热力站模拟器。服务默认加载 `10` 台设备：`heating-station` 通过 Web/HTTP、Modbus TCP、Siemens S7、OPC UA、IEC 61850 MMS 和 MQTT 暴露实时模型，另外 `9` 台 Web 虚拟设备用于多设备状态、点位写入和故障场景联调。

## 当前模型

- 主设备 ID：`heating-station`，名称：一号热力站，承载完整热工闭环和实际协议监听。
- 扩展设备 ID：`virtual-station-02` 至 `virtual-station-10`，每台包含 `16` 个因果联动点位，覆盖采集时间、温度设定、阀门设定/反馈、泵启停、频率设定/反馈、功率、供回温、供回压、压差、流量和热量。
- 扩展设备带有 Modbus/S7/OPC UA/MQTT/HTTP 映射标签，但只通过统一 Web API 提供控制，不额外占用物理协议监听端口。
- 当前生成 `2` 个二次分区；每区 `3` 台循环泵、`3` 台补水泵和 `2` 个分区调节阀。
- 点位采用统一字段名，例如 `m_001t`、`m_003q`、`m_039qc_1`、`m_001opening_1_1`、`m_007f_2_3`。
- `pid` 使用 `int`；`aligntime` 使用 RFC3339 时间字符串并标注 `database_type=timestamptz`；其余字段按表定义标注 `numeric` 或 `int`。
- 每个点位返回 `name`、`unit`、`database_type`、`category`、`remark`、`logic`、`depends_on`、`writable` 和协议地址元数据。
- `m_002t_n` 按示例规则展开为 `m_002t_1` 至 `m_002t_5`，其中 `n=1..5`，不产生字面字段 `m_002t_n`。
- 二次侧 `_n`、`_n_m` 点位由 `heatingStationZones`、`heatingStationPumps` 生成；扩区时不需要复制业务逻辑。

## 主要联动关系

- 一次温差：`m_003t = m_001t - m_002t`。
- 一次压差：`m_003p = (m_001p - m_002p) × 1000`。
- 一次流量：`m_003q = m_001q`，保证汇总流量字段始终有值。
- 水侧热量：`m_003qc = m_001qc - m_002qc`；分区瞬时热量按 `0.0041868 × 流量 × 温差` 计算。
- 累计流量、累计热量、电量按真实时间间隔积分，不因 Web 刷新频率改变。
- 阀门设定值经过一阶迟滞形成实际开度；实际开度影响流量、供回压差和温度。
- 分区阀开大时，`m_001opening_n` 逐步跟随 `m_005opening_n`，`m_039q_n` 和 `m_039qc_n` 上升；固定泵频率下，阀阻减小使 `m_008p_n` 通常下降。关阀时按相反方向变化。
- 泵频率设定经过一阶迟滞形成反馈；运行状态由实际频率判断，功率按频率三次方近似，电流由功率换算。
- 一次侧供回阀共同影响 `m_003q`；旁通阀开大使 `m_003q_p` 增加，同时减少参与换热的有效流量和可传递热量。
- `virtual-station-02` 至 `virtual-station-10` 使用同一条设备因果链：`pump_running`、`pump_frequency_setpoint`、`valve_setpoint` → 实际反馈 → 流量/压差 → 供回温/热量 → 泵功率。
- 温度、流量、阀位和频率均带一阶惯性；累计流量、累计热量和电量只做时间积分，不随瞬时命令跳变。
- 补水泵、瞬时补水流量和水箱液位构成质量平衡；液位异常联动 `m_001sw`。
- `m_aclostalarm`、`m_001com`、`m_001ss`、安全阀和故障场景共同反映供电、通信和报警状态。
- `auto` 模式执行热工闭环；`manual` 模式保留人工设定。`m_plc_control_mode` 与设备模式双向同步。
- `m_004sett_n` 与 `m_026t_n`、`m_005opening_n` 与 `m_001opening_n` 为兼容别名；`m_adjust_value_n` 可按 0/1 对设定温度上调/下调。

## Web 调试台

- 设备管理：<http://127.0.0.1:18082/>
- 协议入口总览：<http://127.0.0.1:18082/protocols>
- Modbus TCP 工作台：<http://127.0.0.1:18082/protocols/modbus>（数据区、寄存器偏移、缩放与功能码）
- Siemens S7 工作台：<http://127.0.0.1:18082/protocols/s7>（DB1、DBD/DBX 偏移与数据类型）
- OPC UA 工作台：<http://127.0.0.1:18082/protocols/opcua>（namespace、NodeId、质量与读写权限）
- IEC 61850 工作台：<http://127.0.0.1:18082/protocols/iec61850>（IED、逻辑设备、GGIO1、ObjectReference 与功能约束）
- MQTT 工作台：<http://127.0.0.1:18082/protocols/mqtt>（Broker、Topic、QoS / Retain、遥测报文与单点/批量命令；登录后直接显示并可复制 MQTT 账号与密码）
- HTTP / REST 工作台：<http://127.0.0.1:18082/protocols/http>（API 测试用例、状态码与响应断言、登录 Cookie、curl 生成及请求历史）
- 页面与全部 `/api/` 接口统一要求登录；浏览器登录后自动携带 HttpOnly 会话 Cookie，不再使用独立 API Token。
- Web 登录账号、密码和会话密钥分别来自 `IOT_SIM_WEB_USERNAME`、`IOT_SIM_WEB_PASSWORD`、`IOT_SIM_WEB_SESSION_SECRET`。
- 页面支持搜索设备名称、ID、协议，并支持按字段名、中文名称搜索、按 `category` 过滤。
- 设备页首屏直接说明阀门、泵、流量、压差、温差、热量与功率的物理联动；“查看联动规则”提供完整因果关系说明。
- 协议卡片用文字区分“已配置 / 未配置 / 读取失败”，协议工作台的端点与连接参数均可一键复制。
- 六个协议工作台均可选择当前设备，地址映射、实时值和 CSV 导出随设备同步切换。
- “查看联动规则”“新增设备”“设备设置”“新增点位”均使用操作弹窗，写操作直接复用当前登录会话。
- 配置 `database_file` 后，自定义设备、设备状态、点位定义和显式写入值统一保存到 SQLite；旧版 `points_file` 只在首次创建数据库时迁移一次。
- 支持 `normal`、`high-load`、`network-fault`、`stale-data` 场景。

## 协议端点

| 协议 | 端点 | 数据范围 |
| --- | --- | --- |
| Web / HTTP | `http://127.0.0.1:18082` | 全部点位、元数据、控制和事件 |
| Modbus TCP | `127.0.0.1:1502` | `unit_id=1`，核心测量、设定、状态 |
| Siemens S7 | `127.0.0.1:1102` | `rack=0`、`slot=1`、`DB1` |
| OPC UA | `opc.tcp://127.0.0.1:4840` | `ns=2` 下全部点位，可写属性支持写入 |
| IEC 61850 MMS | `127.0.0.1:8102` | domain=`HeatStationIEDLD0`，8 个 `GGIO1` MV 测量，只读 `FC=MX` |
| MQTT | `127.0.0.1:1883` | 全部点位遥测和 JSON 命令 |

MQTT topic 与凭据：

- 遥测发布：`simulator/heating-station/telemetry`
- 命令订阅：`simulator/heating-station/command`
- Broker 账号、密码来自 `IOT_SIM_MQTT_USERNAME`、`IOT_SIM_MQTT_PASSWORD`；登录 MQTT 工作台后可查看、显示/隐藏并复制。
- MQTT 命令示例：`{"point":"m_026t_1","value":58}`，也支持 `{"values":{"m_026t_1":58,"m_027p_1":180}}`。

## 常用地址

| Modbus 数据区 | 逻辑地址 | 点位偏移 | 读取功能码 | 写入功能码 | 协议权限 |
| --- | --- | --- | --- | --- | --- |
| Coil | `00001+` | `COIL0+` | FC01 | FC05 / FC15 | 按点位权限读写 |
| Discrete Input | `10001+` | `DI0+` | FC02 | — | 只读 |
| Input Register | `30001+` | `IR0+` | FC04 | — | 只读 |
| Holding Register | `40001+` | `HR0+` | FC03 | FC06 / FC16 | 按点位权限读写 |

Holding Register `0..5` 依次为 `m_026t_1`、`m_027p_1`、`m_001opening_1`、`m_005f_1`、`m_001f`、`m_001opening`；缩放系数写在点位地址元数据中。Input Register `0..15` 为一次侧和二次1区核心测量，Coil `0..3` 为 PLC 模式与控制状态，Discrete Input `0..4` 为报警及设备状态。

S7 `DB1.DBD0..60` 为核心测量，`DB1.DBD64..76` 为 `m_026t_1`、`m_027p_1`、`m_001opening_1`、`m_005f_1` 四个 REAL 设定值；`DB1.DBX80.0..7` 为控制与报警位。

IEC 61850 使用 RFC 1006/COTP/ACSE/MMS，客户端需指定测试端口 `8102`。`HeatStationIEDLD0/GGIO1.AnIn1..8.mag.f` 依次映射 `m_001t`、`m_002t`、`m_001p`、`m_002p`、`m_003q`、`m_003qc`、`m_004t_1`、`m_005t_1`；每个 MV 同时提供 `q` 和 `t`。Linux 版本默认只启用只读 MMS，未启用属于二层组播的 GOOSE 和 SV。

## API 示例

所有 API 先通过 `/login` 建立会话。下面的 Cookie 文件应仅由当前用户读取，使用完可删除。

```bash
set -a
. /etc/iot-device-simulator.env
set +a

COOKIE_FILE=./iot-simulator.cookies
curl -sS -c "$COOKIE_FILE" -X POST \
  --data-urlencode "username=$IOT_SIM_WEB_USERNAME" \
  --data-urlencode "password=$IOT_SIM_WEB_PASSWORD" \
  http://127.0.0.1:18082/login

curl -b "$COOKIE_FILE" http://127.0.0.1:18082/api/v1/state
curl -b "$COOKIE_FILE" http://127.0.0.1:18082/api/v1/devices/heating-station
curl -b "$COOKIE_FILE" http://127.0.0.1:18082/api/v1/http-device/telemetry

# 查看默认 10 台设备
curl -b "$COOKIE_FILE" http://127.0.0.1:18082/api/v1/devices

# 新增自定义设备
curl -b "$COOKIE_FILE" -X POST \
  -H "Content-Type: application/json" \
  -d '{"id":"custom-station-11","name":"十一号换热站","protocol":"http","enabled":true}' \
  http://127.0.0.1:18082/api/v1/devices

# 为设备新增自定义点位
curl -b "$COOKIE_FILE" -X POST \
  -H "Content-Type: application/json" \
  -d '{"id":"room_temperature","name":"室内温度","type":"float","value":22.5,"unit":"℃","writable":true,"auto":true}' \
  http://127.0.0.1:18082/api/v1/devices/custom-station-11/points

curl -b "$COOKIE_FILE" -X PATCH \
  -H "Content-Type: application/json" \
  -d '{"mode":"manual","fault":"none"}' \
  http://127.0.0.1:18082/api/v1/devices/heating-station

curl -b "$COOKIE_FILE" -X POST \
  -H "Content-Type: application/json" \
  -d '{"value":58}' \
  http://127.0.0.1:18082/api/v1/devices/heating-station/points/m_026t_1

# 主动退出并清除本地 Cookie
curl -b "$COOKIE_FILE" -X POST http://127.0.0.1:18082/logout
rm -f "$COOKIE_FILE"
```

## 配置、构建与运维

- 配置文件通过 `-config` 指定；运行凭据使用环境变量。
- Linux 可选集成 `libIEC61850 v1.6.2`；macOS 构建会跳过 IEC 61850 MMS。

```bash
gofmt -w *.go
go test -count=1 ./...
go vet ./...
go build -trimpath -o iot-device-simulator .
```

不要把包含运行凭据的环境文件提交到版本库。

`libIEC61850` 采用 GPL-3.0；如果分发静态链接后的程序，需要按 GPL-3.0 履行相应义务，或向 MZ Automation 获取商业许可。

# iot-edge-gateway

工业边缘网关系统（Go 实现），负责从工业现场设备采集数据，通过 MQTT 上报至云平台，同时提供 Web 管理仪表盘。

## 架构

```
Modbus TCP/RTU 设备
        │
        ▼
Collector（按点表采集、缩放）
        │ Reading
        ▼
Manager（转换为 protobuf Telemetry）
        │
        ├────────▶ MQTT Reporter ────────▶ Cloud MQTT Broker
        │
        └────────▶ HTTP Server ─────────▶ Web 管理仪表盘

Redis DataBus 与 InfluxDB Writer 为可选模块，当前未接入主链路。
```

## 目录结构

```
iot-edge-gateway/
├── cmd/
│   ├── gateway/         # 网关主程序入口
│   └── simulator/       # Modbus 从站模拟器（用于开发调试）
├── config/
│   └── config.yaml      # 网关配置文件
├── deploy/
│   └── mosquitto.conf   # MQTT Broker 配置文件
├── frontend/            # Vue 3 前端（管理仪表盘）
│   └── src/
│       └── App.vue      # 单文件 SPA 应用
├── internal/
│   ├── api/             # HTTP API 接口
│   ├── bus/             # 内部数据总线（Redis Pub/Sub）
│   ├── collector/       # Modbus 数据采集器（TCP + RTU）
│   ├── config/          # 配置文件解析
│   ├── daemon/          # 守护进程管理器
│   ├── reporter/        # MQTT 上报模块
│   └── storage/         # InfluxDB 时序数据写入
├── docker-compose.yml   # 一键启动所有依赖服务
├── Dockerfile           # 网关服务镜像构建
└── go.mod
```

## 核心模块说明

### 1. 数据采集器 (collector)

负责与现场 Modbus 设备通信，支持两种传输模式：

| 模式 | 说明 |
|------|------|
| **Modbus TCP** | 通过 TCP/IP 网络连接设备，默认地址 `127.0.0.1:502` |
| **Modbus RTU** | 通过串口（RS-232/RS-485）连接设备，支持配置波特率、数据位、停止位、校验位 |

采集器启动后立即轮询，之后每 5 秒触发一次，上一轮未结束时不会并行启动下一轮。RTU 模式实现了完整的帧编解码（CRC16 校验、3.5 字符帧间隔）。

每轮按通信端点分组，由有限个 Worker 并发采集。相同 TCP `endpoint` 的设备按配置顺序读取，全部 RTU 设备共用一个串口并串行读取。不同组的结果按完成情况串行入队，不保证跨设备的全局顺序。慢设备仍可能延长整轮时间。

TCP 和 RTU 都使用功能码 03，按地址合并连续的保持寄存器，每批最多 125 个，不跨越点表空洞。相同寄存器只读一次，各点独立缩放。任一批读取失败时，本轮不发布该设备的残缺数据。

独立发送协程按入队顺序上报。示例配置启用 SQLite 持久队列；旧配置省略 `mqtt.outbox_path` 或设为空字符串时，仍使用 128 条的内存队列，满时采集回调等待空位。内存模式停机时最多给队列 10 秒启动剩余发送，已开始的发送会等待返回；不支持离线启动和失败补传。

### 2. 数据总线 (bus，可选模块)

提供基于 Redis Pub/Sub 的内部消息总线。目前主链路采用 Collector → Manager → 发送队列 → MQTT，Redis 模块尚未启用。

### 3. 时序存储 (storage，可选模块)

提供 InfluxDB 2.x 写入组件，目前尚未接入主链路。

### 4. MQTT 上报 (reporter)

采集结果由 Manager 转换成 protobuf，并通过 MQTT 上报云平台 Broker，保持 QoS 1 和 `retained=false`。迁移期可用 `encoding: dual` 同时发送 JSON 和 protobuf。

#### SQLite 断网续传

- 采集回调先同步写入 SQLite，再通知后台发送。Broker 不可用时仍可启动采集；数据库打不开则启动失败。首次启动和重启都会主动扫描积压数据，无需等新采集。
- 按入库顺序发送，失败后以 1、2、4 秒递增至最多 30 秒重试。收到 Broker 的 PUBACK 后才删除记录，双发模式需两次确认。停机等待当前发送结束，剩余记录下次启动继续发送。
- 重试保留原主题、编码、采集时间和序号。确认丢失、双发部分成功或确认后删除前掉电可能重复投递，云端应按网关 ID、设备 ID、采集时间和序号去重。PUBACK 不代表云端已入库。
- 每个网关独占一个数据库，路径相对进程工作目录。Compose 用 `gateway-data` 卷保存 `/app/data`。切换 Broker 前应排空或隔离旧库。长期断网或首条记录持续失败会积压，当前未设容量上限；请监控磁盘，写入失败会记录日志且该条无法补传。

### 5. HTTP API + 前端

- **API**: 提供 `/api/health` 健康检查端点
- **前端**: Vue 3 单页应用，构建产物嵌入 Go 二进制中，单文件部署。包含仪表盘、设备管理、系统日志、系统设置四个页面

## 快速开始

### 前置条件

- Docker & Docker Compose
- Go 1.26+（仅本地编译需要）

### 1. 启动基础设施

```bash
docker-compose up -d mosquitto redis influxdb
```

这会启动：
- **Mosquitto** MQTT Broker → `localhost:7805`
- **Redis** → `localhost:7807`
- **InfluxDB 2.x** → `localhost:7809`

### 2. 配置设备

编辑 `config/config.yaml`，根据实际设备修改：

```yaml
gateway:
  id: "gateway_01"
mqtt:
  enabled: true
  broker_url: "tcp://127.0.0.1:7805"
  client_id: "gateway_01"
  topic_prefix: "gateways/gateway_01/devices"
  encoding: "protobuf" # protobuf 或 dual
  outbox_path: "data/mqtt.db"
devices:
  - id: "temp_sensor_01"     # 设备唯一标识
    protocol: modbus          # 协议（目前仅支持 modbus）
    transport: rtu            # 传输方式：tcp 或 rtu
    address: 1                # Modbus 从站地址
    points:
      - name: "temperature"   # 数据点名称
        register: 0           # 寄存器地址
        type: uint16          # 数据类型
        scale: 0.1            # 缩放系数（原始值 × scale = 实际值）
```

对于 TCP 设备，设置 `transport: tcp` 并用 `endpoint` 指定设备地址；未配置时默认连接 `127.0.0.1:502`。

对于 RTU 设备，还需配置串口参数：

```yaml
serial:
  port: "COM3"      # Windows 串口；Linux 上如 /dev/ttyUSB0
  baud_rate: 9600
  data_bits: 8
  stop_bits: 1
  parity: "none"
```

### 3. 启动网关

**方式一：Docker Compose 一键启动**

```bash
docker-compose up -d
```

**方式二：本地编译运行**

```bash
# 构建前端
cd frontend && npm ci && npm run build

# 将构建产物拷贝到 cmd/gateway/web/ 目录
# 然后编译网关
go build -o gateway ./cmd/gateway

# 运行
./gateway
```

启动后访问 `http://localhost:7819` 打开管理仪表盘。

### 4. 使用模拟器（开发调试）

如果没有真实 Modbus 设备，可以使用内置的模拟器：

```bash
# TCP 模式模拟器（默认监听 :502）
go run ./cmd/simulator -mode tcp

# RTU 模式模拟器（需要串口，可配合虚拟串口使用）
go run ./cmd/simulator -mode rtu -port COM1 -baud 9600
```

## 配置参考

完整的 `config/config.yaml` 配置项说明：

| 配置节 | 字段 | 说明 | 默认值 |
|--------|------|------|--------|
| `gateway` | `id` | 网关唯一标识 | — |
| `mqtt` | `broker_url` | MQTT Broker URL | — |
| `mqtt` | `outbox_path` | SQLite 待发送数据库路径，留空使用内存队列 | 空 |
| `mqtt` | `topic_prefix` | 遥测主题前缀 | — |
| `mqtt` | `encoding` | `protobuf` 或迁移期 `dual` | `protobuf` |
| `collector` | `max_concurrency` | 每轮最大并发组数，缺省或 0 使用默认值，1 为串行，负数无效 | `10` |
| `daemon` | `health_check_interval_sec` | 保留配置，当前未启用 | `10` |
| `bus` | `redis_addr` | Redis 地址 | `127.0.0.1:7807` |
| `serial` | `port` | 串口路径 | `COM3` |
| `serial` | `baud_rate` | 波特率 | `9600` |
| `serial` | `data_bits` | 数据位 | `8` |
| `serial` | `stop_bits` | 停止位 | `1` |
| `serial` | `parity` | 校验位 (none/even/odd) | `none` |
| `devices` | `id` | 设备唯一标识 | — |
| `devices` | `protocol` | 协议类型 | `modbus` |
| `devices` | `transport` | 传输方式 (tcp/rtu) | `tcp` |
| `devices` | `endpoint` | Modbus TCP 设备地址 | `127.0.0.1:502` |
| `devices` | `address` | Modbus 从站地址 | `1` |
| `devices[].points` | `name` | 数据点名称 | — |
| `devices[].points` | `register` | 保持寄存器地址 | `0` |
| `devices[].points` | `type` | 数据类型 | `uint16` |
| `devices[].points` | `scale` | 缩放系数 | `1.0` |
| `storage` | `influxdb_url` | InfluxDB 地址 | `http://127.0.0.1:7809` |
| `storage` | `influxdb_token` | InfluxDB 认证 Token | — |
| `storage` | `influxdb_org` | InfluxDB 组织名 | `gateway` |
| `storage` | `influxdb_bucket` | InfluxDB 存储桶 | `default` |
| `server` | `port` | HTTP 服务端口 | `7819` |

## 数据流

```
1. 网关启动 → 加载 config.yaml
2. Daemon Manager → 启动 Collector
3. Collector → 每 5s 轮询设备（Modbus TCP / RTU）
4. Collector → 按点表应用寄存器地址和缩放系数，生成 Reading
5. Manager → 将 Reading 转换为 protobuf Telemetry
6. Reporter → 使用 QoS 1 通过 MQTT 上报云平台
7. HTTP Server → 提供 /api/health + Vue 前端界面

Redis DataBus 和 InfluxDB Writer 当前是预留模块，尚未接入上述主链路。
```

## 技术栈

| 层级 | 技术 |
|------|------|
| 语言 | Go 1.26 |
| HTTP 框架 | Gin |
| MQTT 客户端 | Eclipse Paho |
| 消息总线 | Redis Pub/Sub |
| 时序数据库 | InfluxDB 2.x |
| 串口通信 | go.bug.st/serial |
| 前端 | Vue 3 + Vite |
| 容器化 | Docker + Docker Compose |

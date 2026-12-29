# 真实 A2A 与 MCP 调用监控验证

[English](README.md) | 中文

本目录包含两层互补的验证：

- `go test ./integration/monitoring` 使用 mock Polaris gRPC 注册中心和
  loopback HTTP fixture，运行自包含的自动回归。
- `run-local-pull.sh` 和 `run-cloud-push.sh` 使用真实示例 Agent、MCP Server
  和 monitoring caller，连接真实 Polaris 环境。

真实运行脚本不需要 LLM key。Agent B 是确定性 Agent，MCP Server 提供
确定性的 `get_weather` 和 `add` 工具。

## 文件说明

| 文件 | 作用 |
| --- | --- |
| `monitoring_test.go` | 使用 mock Polaris 和 HTTP fixture 的本地 Pull/Push 自动测试 |
| `fixtures_test.go` | loopback Agent、MCP、微服务和 mock Polaris fixture |
| `lib.sh` | 远端资源准备、进程、指标、清理和归档公共逻辑 |
| `run-local-pull.sh` | 连接真实 Polaris，验证主调端 Pull `/metrics` |
| `run-cloud-push.sh` | 连接真实 Polaris，验证 Pushgateway 接收 v2 PUT |
| `cleanup.sh` | 停止中断或保留运行的进程并清理其归属的远端资源 |
| `pack-logs.sh` | 打包全部运行记录，便于从云端回传 |
| `build-materials.sh` | 交叉编译示例与场景二进制并生成云端物料包 |
| `scenario.sh` | mixed 失败与耗时场景公共逻辑 |
| `cmd/scenario-endpoints/` | 注册到真实 Polaris 的场景化 Agent/MCP endpoint |
| `cmd/scenario-caller/` | 发起快、慢、403、503 和工具错误调用的 caller |
| `cmd/push-relay/` | 把主调端的 v2 PUT 转发到目标网关并记录接收标记 |

## 每层验证什么

| 层级 | Polaris | Agent 与 MCP endpoint | 指标接收端 |
| --- | --- | --- | --- |
| `go test` | 进程内 mock gRPC 注册中心 | `httptest` fixture | 真实 SDK 插件，本地 Pull 端口或 Pushgateway 协议接收端 |
| `run-local-pull.sh` | 真实 Polaris | 真实示例二进制 | 真实主调端 `GET /metrics` |
| `run-cloud-push.sh` | 真实 Polaris | 真实示例二进制 | Pushgateway 已接收的本次运行批次记录 |

真实运行脚本会验证注册、发现、AgentCard metadata、MCP metadata、MCP
Service Contract 工具、A2A 单次与流式调用和 MCP Tool 调用。本地 Pull 验证导出的
指标内容；云端 Push 只验证 Pushgateway 是否接收 Agent 和 MCP 批次。

它们不验证生产 Pushgateway 持久化、Barad 接入、留存、去重或完整生产监控链路。

## 指标语义

七项 v2 指标按标签组和采集窗口聚合。每个 Pull 或 Push 周期封存并重置窗口，
因此指标不会跨周期持续累加。

| 指标 | 含义 |
| --- | --- |
| `upstream_rq_total` | 当前标签组的逻辑调用总数 |
| `upstream_rq_success` | SDK 调用结果状态为成功的调用数 |
| `upstream_rq_4xx` | 实际 HTTP 状态为 400 至 499 的调用数 |
| `upstream_rq_5xx` | 实际 HTTP 状态为 500 至 599 的调用数 |
| `upstream_rq_timeout` | 当前标签组所有有效调用耗时之和 |
| `upstream_rq_max_timeout` | 当前标签组单次调用耗时最大值 |
| `upstream_rq_min_timeout` | 当前标签组单次调用耗时最小值 |

`upstream_rq_timeout` 虽然沿用了历史名称，但它表示**总耗时**，不是超时次数。
三项耗时指标都按小数毫秒导出。

同一标签组有两次成功调用，耗时分别为 20 ms 和 120 ms 时：

```text
upstream_rq_total       2
upstream_rq_success     2
upstream_rq_timeout     140
upstream_rq_max_timeout 120
upstream_rq_min_timeout 20
```

只有一次 40 ms 调用时，总耗时、最大耗时和最小耗时都是 40。

4xx/5xx 只按实际 HTTP 状态分类，不按业务 RetCode 分类：

- HTTP 403：`total=1`、`success=0`、`4xx=1`、`5xx=0`。
- HTTP 503：`total=1`、`success=0`、`4xx=0`、`5xx=1`。
- HTTP 200 但 MCP 返回 `isError=true`：`total=1`、`success=0`、
  `4xx=0`、`5xx=0`。

只有非空且非负的 Delay 才是有效耗时样本。没有有效耗时样本时，
`upstream_rq_timeout` 为 `0`，最大和最小耗时序列不会导出。

## 前置条件

本地 Pull 验证需要：

- Go 1.21 或更新版本。
- `bash`、`curl`、`jq`、`awk`、`cmp` 和 `ps`。
- 可访问 Polaris Discovery gRPC 和 Console HTTP。
- Polaris 支持 AgentCard 和 MCP Service Contract。

云端物料包需要：

- `bash`、`curl`、`jq`、`awk`、`cmp` 和 `ps`。
- ZIP 包需要 `unzip`。
- 可访问 Polaris 和接受现有 v2 分组路径并返回 HTTP 200/202 的 Pushgateway。
  持久化、去重和完成分钟聚合属于网关侧独立验证。
- 不需要 Go 工具链。

打包机需要：

- Go 1.21 或更新版本，并能解析 `go.mod` 中固定的依赖。
- `jq`，输出 ZIP 时还需要 `zip`。
- 目标 OS/CPU 架构与云端一致。

## Polaris 配置

`POLARIS_SERVER` 只填写主机名或 IP，不带端口和 URL scheme：

```bash
export POLARIS_SERVER=<polaris-host>
```

默认端口：

```text
Discovery gRPC: 8091
Console HTTP:   8090
```

需要时覆盖：

```bash
export POLARIS_GRPC_PORT=8091
export POLARIS_HTTP_PORT=8090
```

Polaris 默认不开启鉴权，因此以下环境变量都是可选的：

```bash
export POLARIS_TOKEN=<discovery-token>
export POLARIS_SERVICE_TOKEN=<registration-token>
export POLARIS_CONSOLE_TOKEN=<console-token>
```

未设置时，脚本不会发送 `X-Polaris-Token`，也不会因为缺少 Token 主动失败。

Token 只从环境变量读取，不接受命令行参数，也不会写入状态文件或物料包。

## 本地 Pull 验证

在仓库根目录执行：

```bash
POLARIS_SERVER=<polaris-host> \
./integration/monitoring/run-local-pull.sh
```

脚本会：

1. 没有现成物料二进制时，构建 Agent Provider、MCP Server 和 monitoring caller。
2. 确保 namespace 和两个唯一名称的服务存在。
3. 在 loopback 启动一个真实 Agent B 和一个真实 MCP Server。
4. 等待两个服务各出现一个健康实例。
5. 验证 MCP Service Contract 暴露 `get_weather` 和 `add`。
6. 先启动 Pull 抓取，再运行真实 monitoring caller。
7. 在调用进行期间捕获主调端 `GET /metrics` 的每个不同窗口，合并本轮覆盖的窗口后
   验证全部调用序列。

每个 Pull 响应都包含 `X-Polaris-Metrics-Window-ID`。运行器使用该 ID 而不是指标正文
区分同一窗口的重复抓取和内容恰好相同的相邻窗口。
8. 默认停止进程并删除两个归属服务。

常用参数：

```bash
./integration/monitoring/run-local-pull.sh \
  --polaris-server <polaris-host> \
  --namespace go-agent-naming-examples \
  --metrics-port 28081 \
  --metrics-interval 15s \
  --verify-timeout 90s
```

需要保留服务供检查时使用 `--keep-remote`。

## mixed 失败与耗时场景

使用 `--scenario mixed` 保留真实 Polaris 注册、发现、A2A Resolver、MCP Pool
和 v2 指标链路，同时让 endpoint 返回确定性的成功、失败和不同耗时：

```bash
POLARIS_SERVER=<polaris-host> \
./integration/monitoring/run-local-pull.sh --scenario mixed
```

该场景会执行：

- 两次成功的 Agent `SendMessage`，分别使用快响应和慢响应。
- 一次成功的 Agent `SendStreamingMessage`。
- 一次 Agent HTTP 403 和一次 Agent HTTP 503。
- 两次成功的 MCP `search`，分别使用快响应和慢响应。
- 一次 MCP `search` HTTP 403 和一次 MCP `search` HTTP 503。
- 一次 MCP `lookup`，HTTP 200 但返回 `isError=true`。

Pull 验证在合并本轮覆盖的窗口后，要求精确得到 8 组序列和 56 个样本。两个多调用
成功组必须满足：

```text
upstream_rq_timeout > upstream_rq_max_timeout
upstream_rq_max_timeout > upstream_rq_min_timeout
upstream_rq_timeout >= upstream_rq_max_timeout + upstream_rq_min_timeout
```

单调用组的总耗时、最大耗时和最小耗时必须相等。
耗时比较允许 1 纳秒（`0.000001` 毫秒）的误差，用于覆盖整数纳秒到小数毫秒的转换。

### Pull 通过标准

合并后的 Pull 结果必须精确包含 4 组调用序列和 28 个调用样本：

| 实例类型 | 方法 | Tool | 结果 |
| --- | --- | --- | --- |
| `agent` | `SendMessage` | 空 | success |
| `agent` | `SendStreamingMessage` | 空 | success |
| `mcp` | `tools/call` | `get_weather` | success |
| `mcp` | `tools/call` | `add` | success |

每组必须包含以下七项指标：

```text
upstream_rq_total
upstream_rq_success
upstream_rq_4xx
upstream_rq_5xx
upstream_rq_timeout
upstream_rq_max_timeout
upstream_rq_min_timeout
```

每次真实示例调用必须满足：

- `upstream_rq_total` 为 `1`。
- `upstream_rq_success` 为 `1`。
- `upstream_rq_4xx` 和 `upstream_rq_5xx` 为 `0`。
- 三项耗时指标都大于零。
- `callee_instance` 非空。
- 服务发现、MCP 初始化和 `tools/list` 不产生调用样本。

## 打包、云端部署与验证

### 两种包

| 包 | 打包命令 | 产物 | 入口 | 验证内容 |
| --- | --- | --- | --- | --- |
| 监控专用包 | `./integration/monitoring/build-materials.sh --target linux/amd64` | `integration/monitoring/.build/dist/go-agent-naming-monitoring-linux-amd64.zip` | `run-local-pull.sh`、`run-cloud-push.sh` | 真实 Polaris 的 Pull 指标内容；真实网关是否接收 v2 批次 |
| 仓库级 integration 包 | `./integration/build-materials.sh --target=linux/amd64`，或 `make -C integration package TARGET=linux/amd64` | `integration/dist/go-agent-naming-integration-linux-amd64-bin-<YYYYMMDD-HHMMSS>.zip` | `integration/verify_all.sh` | 真实 Polaris 全套套件、`monitoring.test` 回归，以及真实监控验证（默认 Push，可选 Pull/none） |

integration 包会在 `integration/bin/<os>-<arch>/` 下包含测试二进制、监控二进制
（`agent-provider`、`mcp-server`、`monitoring-caller`、`scenario-endpoints`、
`scenario-caller`、`push-relay`）和 AgentCard provider/client。
`integration/verify_all.sh` 会先运行套件，再执行真实监控验证，默认使用 Push；
传 `--monitoring-mode=pull` 或 `--monitoring-mode=none` 可改为 Pull 或跳过。
Push 地址依次取 `--pushgateway-address`、`POLARIS_PUSHGATEWAY_ADDRESS`，最后
回退到 `http://<POLARIS_SERVER>:9091`。监控专用包仍可用于只在根目录执行监控的
场景；integration 包说明见 [上级目录 README](../README.zh_CN.md)。

### 打包监控专用包

在仓库根目录执行：

```bash
./integration/monitoring/build-materials.sh --target linux/amd64
```

默认输出：

```text
integration/monitoring/.build/dist/
  go-agent-naming-monitoring-linux-amd64.zip
```

脚本结束会打印产物路径、大小、文件数和 sha256，并在有 `unzip` 时用 `unzip -tq`
自检。常用参数：

| 参数 | 作用 |
| --- | --- |
| `-o, --output PATH` | 自定义输出路径，必须以 `.zip` 或 `.tar.gz` 结尾 |
| `--target OS/ARCH` | 目标平台，默认 `linux/amd64`，也可用环境变量 `POLARIS_MONITORING_PACKAGE_TARGET` |
| `--clean` | 只清理 `.build/dist` |
| `GO_BIN` | 指定 go 可执行文件 |

包内包含：

- `bin/`：`agent-provider`、`mcp-server`、`monitoring-caller`、
  `scenario-endpoints`、`scenario-caller` 和 `push-relay`，均为 `CGO_ENABLED=0`
  静态编译。
- 运行脚本：`lib.sh`、`scenario.sh`、`run-local-pull.sh`、`run-cloud-push.sh`、
  `cleanup.sh`、`pack-logs.sh` 和 `lib/cleanup_common.sh`。
- `README.md`、`README.zh_CN.md`、`USAGE.txt` 和 `PACKAGE-INFO.txt`。

包内不含 Token 和运行地址。`PACKAGE-INFO.txt` 记录分支、提交、`git_dirty` 和目标
平台；在干净工作区打包时 `git_dirty=no`，便于把结果对应到具体提交。`go.mod` 中的
依赖 pin 变化后需要重新打包。

### 上传与解压

```bash
unzip go-agent-naming-monitoring-linux-amd64.zip
cd go-agent-naming-monitoring
cat PACKAGE-INFO.txt
command -v bash curl jq awk cmp ps
```

云端主机不需要 Go 工具链。

### 云端验证顺序

1. **自包含监控回归**（integration 包根目录，不需要 Polaris）：

   ```bash
   integration/bin/linux-amd64/monitoring.test -test.count=1 -test.v -test.timeout=10m
   ```

   它是预编译的 `go test ./integration/monitoring`，使用进程内 mock Polaris 和回环
   fixture。`TestPullCallMetrics` 精确校验 8 组序列和七项指标，
   `TestPushCallMetrics` 解析实际 Prometheus 文本，核对七项指标、标签、批次头、
   数值和 Agent/MCP 隔离。退出码 0 即通过。

2. **真实 Polaris 全套套件**（integration 包根目录）：

   ```bash
   export POLARIS_SERVER=your-polaris-host
   bash integration/verify_all.sh --run-id=cloud-verify-01
   ```

   依次执行 a2a、a2a-auto-discovery、mcp、skill、a2a-agentcard、a2a-v0、
   monitoring 和 harness，随后执行真实监控验证（默认调用
   `run-cloud-push.sh`）。目标北极星需支持 Agent 服务发现。脚本核对包的目标
   平台，并将汇总日志写入 `integration/.logs/<run-id>.log`。经
   `verify_all.sh` 调用监控时使用 `POLARIS_E2E_NAMESPACE`（默认
   `go-agent-naming-e2e`），而不是独立运行时的默认 `go-agent-naming-examples`。

3. **真实 Pull 指标内容**（监控专用包根目录）：

   ```bash
   POLARIS_SERVER=<polaris-host> ./run-local-pull.sh --scenario mixed
   ```

   通过标准见下文"Pull 通过标准"和 mixed 场景要求：`success` 场景精确 4 组序列、
   28 个样本，`mixed` 场景精确 8 组序列、56 个样本。

4. **真实网关 Push 接收**（监控专用包根目录）：

   ```bash
   POLARIS_SERVER=<polaris-host> \
   ./run-cloud-push.sh --scenario mixed \
     --pushgateway-address http://<pushgateway>:9091
   ```

   `--scenario mixed` 会通过网关发送同一组失败和耗时调用，云端通过条件仍然是远端
   接收成功，具体要求见下一节。

   需要在接收后继续保留转发器、提供方和主调端时：

   ```bash
   POLARIS_SERVER=<polaris-host> \
   ./run-cloud-push.sh --keep-processes \
     --pushgateway-address http://<pushgateway>:9091
   ```

   `--keep-processes` 使用 `nohup` 启动进程，保留 Agent 与 MCP 服务，不归档
   运行目录。Pushgateway 接收两个批次后脚本退出，后续通过 `cleanup.sh` 清理。

   `--keep-processes` 同样适用于 `run-local-pull.sh`，保留的主调端会提供回环
   触发接口：

   ```bash
   POLARIS_SERVER=<polaris-host> \
   ./run-local-pull.sh --keep-processes

   curl -sS -X POST http://127.0.0.1:18080/trigger
   curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
   ```

   每次 `POST /trigger` 会在保留主调端的同一 SDK context 上重放一轮调用，下一个
   Pull 采集窗口会多出一轮调用指标。可用 `--trigger-addr HOST:PORT` 修改地址，
   该接口只允许绑定 loopback。`cleanup.sh --run-id <id>-pull` 用于停止保留进程并
   删除本轮自有服务。

### 真实网关 Push 的通过条件

脚本用本次运行的独立归属标记创建两个 Polaris 服务，再启动提供方和主调端。
本机回环转发器把主调端的实际 v2 PUT 转发到目标网关。网关返回 HTTP 200 或 202 后，
将原始正文和批次元数据写到 `push-receipts/`。
相同批次号只记录一次。原始记录只用于排查，云端脚本不会解析或断言其中的指标正文。

目标网关需提供以下现有分组写入路径。

```text
PUT /metrics/job/polaris-client/callee_instance_type/agent
PUT /metrics/job/polaris-client/callee_instance_type/mcp
```

网关返回 HTTP 200 或 202 即视为接收成功。网关开启写鉴权时，通过
`PUSHGATEWAY_TOKEN` 为转发的 PUT 配置 Bearer Token。

以下两个接收标记都存在后，云端运行通过：

```text
push-agent.accepted.json
push-mcp.accepted.json
```

标记记录 SDKContextID、批次号、完成分钟、网关状态，以及可选的匹配回执。云端环境
不验证 Prometheus 正文。

指标内容由本地 `go test ./integration/monitoring` 验证。`TestPushCallMetrics`
会解析实际 Prometheus 文本，核对七项指标、标签、批次头、数值以及 Agent/MCP
隔离。云端原始记录可供人工排查。持久化和 Barad 查数属于网关侧独立验证。

### 日志回传与清理

监控专用包：

```bash
./pack-logs.sh
./cleanup.sh --latest --dry-run
./cleanup.sh --latest
```

integration 包：

```bash
bash integration/pack-logs.sh --run-id cloud-verify-01
bash integration/cleanup.sh --run-id cloud-verify-01 \
  --delete-service --force --polaris-server "$POLARIS_SERVER"
```

运行记录和服务归属见下文"服务名与清理"和"日志与证据"两节。

## 服务名与清理

每次运行默认创建：

```text
gan-monitor-<run-id>-agent
gan-monitor-<run-id>-mcp
```

直接调用监控脚本时 namespace 默认是 `go-agent-naming-examples`。经
`integration/verify_all.sh` 调用时会显式传入 `--namespace`，使用
`POLARIS_E2E_NAMESPACE`（默认 `go-agent-naming-e2e`），与集成套件共用同一个
namespace。run ID 默认使用当前时间戳，也可以通过 `--run-id` 指定。

每次运行记录已确认的服务归属，并为 MCP Contract 使用该次运行独立的版本号。
清理前重新核对归属标记，仅处理该次运行的 Contract 版本。

运行脚本会自动清理。`--keep-processes` 是明确的例外，它会保留进程和服务直到
执行清理。中断或保留运行后可以执行：

```bash
./integration/monitoring/cleanup.sh --latest --dry-run
./integration/monitoring/cleanup.sh --latest
```

使用 `--run-id <id>-pull` 或 `--run-id <id>-push` 选择运行记录。
清理会停止 `processes.tsv` 中记录的全部进程并核验其身份，删除归属服务后再归档。

## 日志与证据

每次运行写入：

```text
integration/monitoring/.logs/<run-id>-<mode>/
```

主要产物包括：

- `run.log`
- Agent、MCP 和 caller 进程日志
- Polaris 实例和 MCP Contract 响应
- Pull 快照，或 Push 原始批次记录及接收标记
- 指标验证输出
- 不包含 Token 的 `state.env` 和 `processes.tsv`

有 `zip` 时每次完成的运行会自动归档，否则回退为 `.tar.gz`。保留进程的运行由
`cleanup.sh` 在进程停止后归档。回传已完成的运行记录：

```bash
./integration/monitoring/pack-logs.sh
```

## Provider 可达性

Agent Provider、MCP Server 和 monitoring caller 默认运行在同一台机器，并使用
本机访问北极星所用的 IP 监听并注册，caller 通过该地址访问 Provider。

如需广播其他地址（例如 caller 在另一台机器），可以显式指定：

```bash
./run-local-pull.sh --host <reachable-provider-ip>
```

Agent 的 Polaris 注册端口仍为 `1`，真实 A2A HTTP endpoint 通过 AgentCard 发布。
MCP 实例注册真实监听端口和 `mcp-endpoint-path`。

## 常见问题

### 注册或 Console 请求失败

检查：

- `POLARIS_SERVER` 是否只包含主机名或 IP。
- Discovery 和 Console 端口是否可达。
- 仅在开启鉴权时设置 Console 和注册 Token。
- 目标 namespace 是否可创建或已经存在。

### Agent 或 MCP 进程在注册前退出

查看运行目录中对应进程日志。确认 caller 能访问 Provider host，并且必需端口没有被占用。

### MCP Contract 缺失

确认 Polaris 支持 MCP Service Contract，且 MCP Server 日志显示注册成功。脚本使用
`state.env` 记录的本次版本，检查协议 `mcp-streamable-http`，以及当前场景对应的
`get_weather`、`add` 或 `search`、`lookup`。

### Pull 指标验证超时

确认 caller 已输出 `Calls completed`、metrics 端口可达，并等待一个采集周期。
默认周期为 15 秒，默认验证超时为 90 秒。

### Pushgateway 指标验证超时

确认：

- 云端主机可访问 v2 接口，且网关已连接共享库。
- SDK 可以无鉴权写入，或已使用鉴权代理。
- 首个 Push 周期后两个 v2 分组路径返回 HTTP 200 或 202。
- `push-relay.log` 中没有转发或 HTTP 错误。

### 运行脚本找不到监控二进制

integration 包和监控专用包都会包含监控二进制；源码目录需要先执行
`make -C integration build` 或 `make -C integration build-monitoring`。
`run-local-pull.sh` 和 `run-cloud-push.sh` 依次查找 `--bin-dir`、
`integration/monitoring/bin`、`integration/bin/<os>-<arch>` 和
`integration/monitoring/.build/bin`，都没有时用 Go 构建。云端没有 Go 时，
请使用目标平台匹配的物料包或传入 `--bin-dir`。

## 相关文档

- [本地自动测试说明](test.zh_CN.md)
- [英文本地自动测试说明](test.md)
- [可运行监控示例](../../examples/monitoring/README.zh_CN.md)
- [英文可运行监控示例](../../examples/monitoring/README.md)
- [integration 云上部署包说明](../README.zh_CN.md)

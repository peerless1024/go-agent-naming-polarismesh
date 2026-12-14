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
| `run-cloud-push.sh` | 连接真实 Polaris 和 Pushgateway，验证两个 v2 分组 |
| `cleanup.sh` | 停止中断运行的进程并清理其归属的远端资源 |
| `pack-logs.sh` | 打包全部运行记录，便于从云端回传 |
| `build-materials.sh` | 交叉编译三个示例二进制并生成云端物料包 |

## 每层验证什么

| 层级 | Polaris | Agent 与 MCP endpoint | 指标接收端 |
| --- | --- | --- | --- |
| `go test` | 进程内 mock gRPC 注册中心 | `httptest` fixture | 真实 SDK 插件，本地 Pull 端口或 Pushgateway 协议接收端 |
| `run-local-pull.sh` | 真实 Polaris | 真实示例二进制 | 真实主调端 `GET /metrics` |
| `run-cloud-push.sh` | 真实 Polaris | 真实示例二进制 | 真实 Pushgateway v2 分组 |

真实运行脚本会验证注册、发现、AgentCard metadata、MCP metadata、MCP
Service Contract 工具、A2A 单次与流式调用、MCP Tool 调用以及最终 v2 调用指标。

它们不验证生产 Pushgateway 持久化、Barad 接入、留存、去重或完整生产监控链路。

## 前置条件

本地 Pull 验证需要：

- Go 1.21 或更新版本。
- `bash`、`curl`、`jq`、`awk` 和 `ps`。
- 可访问 Polaris Discovery gRPC 和 Console HTTP。
- Polaris 支持 AgentCard 和 MCP Service Contract。

云端物料包需要：

- `bash`、`curl`、`jq`、`awk` 和 `ps`。
- ZIP 包需要 `unzip`。
- 可访问 Polaris 和目标 Pushgateway。
- 不需要 Go 工具链。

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
6. 运行真实 monitoring caller。
7. 轮询主调端 `GET /metrics` 并验证全部调用序列。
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

### Pull 通过标准

Pull endpoint 必须精确包含 4 组调用序列和 28 个调用样本：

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

## 云端 Pushgateway 验证

生成自包含 Linux 物料包：

```bash
./integration/monitoring/build-materials.sh --target linux/amd64
```

默认输出：

```text
integration/monitoring/.build/dist/
  go-agent-naming-monitoring-linux-amd64.zip
```

上传到云端并解压：

```bash
unzip go-agent-naming-monitoring-linux-amd64.zip
cd go-agent-naming-monitoring
```

执行 Push 验证：

```bash
POLARIS_SERVER=<polaris-host> \
./run-cloud-push.sh \
  --pushgateway-address http://<pushgateway>:9091
```

脚本会：

1. 删除已有 Agent 和 MCP v2 Pushgateway 分组，避免旧样本干扰。
2. 启动真实 Agent 和 MCP 示例二进制。
3. 以 Push 模式运行真实 monitoring caller。
4. 从 Pushgateway 回读两个分组。
5. 验证指标和标签。
6. 默认停止进程、删除归属的 Polaris 服务和两个 Pushgateway 分组。

需要保留资源时使用 `--keep-remote` 和 `--keep-pushgateway`。

### Push 通过标准

以下 Pushgateway 分组必须返回 HTTP 200：

```text
/metrics/job/polaris-client/callee_instance_type/agent
/metrics/job/polaris-client/callee_instance_type/mcp
```

Agent 分组必须包含两组序列：

```text
SendMessage
SendStreamingMessage
```

MCP 分组必须包含两组序列：

```text
tools/call, callee_tool="get_weather"
tools/call, callee_tool="add"
```

每个分组必须包含 14 个样本，即 2 组序列乘以 7 项指标。真实示例只发起成功调用，
因此每组应上报一次总数、一次成功、零次 4xx、零次 5xx 和大于零的耗时。

本地自动测试还会针对 Pushgateway 协议接收端验证 v2 PUT 请求头。真实云端脚本
通过实际分组路径证明投递和内容正确，无法在 Pushgateway 接收后重新捕获原始 PUT
请求头。

`PUSHGATEWAY_TOKEN` 是可选项，只用于脚本回读或删除 Pushgateway 分组。当前 caller
配置向指定地址推送时不携带鉴权头。如果 Pushgateway 要求写鉴权，需要增加鉴权代理
或扩展 SDK 配置。

## 服务名与清理

每次运行默认创建：

```text
gan-monitor-<run-id>-agent
gan-monitor-<run-id>-mcp
```

namespace 默认是 `go-agent-naming-examples`。run ID 默认使用当前时间戳，也可以通过
`--run-id` 指定。

服务会写入 owner 标记。清理时会拒绝删除其他 owner 的服务，也会拒绝删除包含非预期
Agent 或 MCP 实例的服务。

运行脚本会自动清理。中断后可以执行：

```bash
./integration/monitoring/cleanup.sh --latest --dry-run
./integration/monitoring/cleanup.sh --latest
```

使用 `--run-id <id>` 选择指定运行记录。

## 日志与证据

每次运行写入：

```text
integration/monitoring/.logs/<run-id>-<mode>/
```

主要产物包括：

- `run.log`
- Agent、MCP 和 caller 进程日志
- Polaris 实例和 MCP Contract 响应
- Pull 或 Pushgateway 指标快照
- 指标验证输出
- 不包含 Token 的 `state.env` 和 `processes.tsv`

有 `zip` 时每次运行会自动归档，否则回退为 `.tar.gz`。回传全部运行记录：

```bash
./integration/monitoring/pack-logs.sh
```

## Provider 可达性

Agent Provider、MCP Server 和 monitoring caller 默认运行在同一台机器，并使用
`127.0.0.1`。当 caller 与 Provider 在同一主机时可以直接使用。

如果 caller 在另一台机器，需要指定可达的广播地址：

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

确认 Polaris 支持 MCP Service Contract，且 MCP Server 日志显示注册成功。脚本要求
存在 type 为 `mcp`、protocol 为 `mcp-streamable-http`、version 为 `1.0.0`，并包含
`get_weather` 和 `add` 的 Contract。

### Pull 指标验证超时

确认 caller 已输出 `Calls completed`、metrics 端口可达，并等待一个采集周期。
默认周期为 15 秒，默认验证超时为 90 秒。

### Pushgateway 指标验证超时

确认：

- 云端主机可访问 Pushgateway 地址。
- SDK 可以无鉴权写入，或已使用鉴权代理。
- 首个 Push 周期后两个 v2 分组路径返回 HTTP 200。
- 初始清理 DELETE 没有被网关拒绝。

## 相关文档

- [本地自动测试说明](test.zh_CN.md)
- [英文本地自动测试说明](test.md)
- [可运行监控示例](../../examples/monitoring/README.zh_CN.md)
- [英文可运行监控示例](../../examples/monitoring/README.md)

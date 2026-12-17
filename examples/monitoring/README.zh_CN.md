[English](README.md) | 中文

# A2A 和 MCP 调用监控

`examples/monitoring` 上报 A2A Agent 调用和 MCP Tool 调用的 v2 七项指标，支持两种运行模式：

- **提问模式（LLM）**：进程内运行一个 LLM Agent，通过北极星发现 MCP Tool，并以 A2A 注册；
  进程内主调端通过北极星发起提问。每次提问都会上报 A2A Agent 调用，以及模型实际发起的
  MCP Tool 调用。
- **确定性回放模式**：未传入问题相关参数时的默认模式。用固定请求调用配置的 Agent 与
  MCP Server，不需要 LLM key。`integration/monitoring` 与 `POST /trigger` 使用该模式。

只有主调端启用 `global.statReporter`。监控默认 Pull（`-mode pull`），可切换为
Push（`-mode push`）。

## LLM 配置

提问模式使用 OpenAI 兼容模型：

```bash
export POLARIS_SERVER=your-polaris-host
export OPENAI_API_KEY=your-key
export OPENAI_BASE_URL=https://your-openai-compatible-endpoint/v1
export MODEL_NAME=deepseek-chat   # 可选
```

`-api-key`、`-base-url`、`-model` 会覆盖对应环境变量。模型服务不要求鉴权时，
`OPENAI_API_KEY` 可以留空。

## 提问模式

先启动提供 `get_weather` 和 `add` 的 MCP Server：

```bash
go run ./examples/mcp/server -service trpc.polaris.examples.monitoring.mcp
```

然后发起一个问题：

```bash
go run ./examples/monitoring \
  -question "深圳今天天气怎么样？再用可用工具计算 19 + 23。"
```

每次启动提问模式时，示例会：

1. 通过北极星发现 MCP Tool。
2. 按需创建 `AI_AGENT` 服务，并把进程内的 LLM Agent 以 `-agent-service` 注册到北极星。
3. 在同一进程、同一 SDK context 内通过北极星 A2A 解析器发送问题。

模型按需调用 MCP Tool，所以一次提问通常会上报一次 A2A Agent 调用
（`callee_instance_type="agent"`，`SendMessage`；加 `-stream` 为
`SendStreamingMessage`），以及每个被使用 Tool 一次 MCP 调用
（`callee_instance_type="mcp"`，`callee_tool="get_weather"` 或 `"add"`）。
两类调用共用同一个 SDK context，会一起出现在 Pull 端点或同一次 Push 中。

更多提问方式：

```bash
# 通过本机回环 HTTP 继续提问
go run ./examples/monitoring -chat-addr 127.0.0.1:18081
curl -sS -X POST http://127.0.0.1:18081/chat \
  -H 'Content-Type: application/json' \
  -d '{"message":"深圳今天天气怎么样？"}'

# 标准输入逐条提问，/exit 退出
go run ./examples/monitoring -interactive

# POST /trigger 重放上一个问题（没有提问过则用默认问题）
go run ./examples/monitoring \
  -question "深圳今天天气怎么样？" \
  -trigger-addr 127.0.0.1:18080
curl -sS -X POST http://127.0.0.1:18080/trigger
```

`POST /chat` 返回 `{"status":"ok","reply":"..."}`（上一提问未结束时返回 HTTP 409，
调用失败返回 HTTP 500），`GET /healthz` 用于探活。`-chat-addr` 与 `-trigger-addr`
只允许绑定 loopback 地址。`-timeout` 限制单次 A2A 调用和初始发现；`-host`、`-port`、
`-registration-port`、`-version` 用于配置进程内 Agent。

提问模式运行期间会注册 AI_AGENT 实例，退出时反注册；AI_AGENT 服务和示例配套的 MCP 服务
会保留在北极星，可用清理脚本或 Console 删除：

```bash
./examples/monitoring/cleanup.sh --dry-run
./examples/monitoring/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"
```

默认会删除 AI_AGENT 服务 `trpc.polaris.examples.monitoring.agent`，以及 MCP 服务
`trpc.polaris.examples.monitoring.mcp` 及其 Service Contract。如果使用了自定义服务名，
通过 `MONITORING_AGENT_SERVICE`、`MONITORING_MCP_SERVICE` 覆盖。

如果不允许自动创建服务，请先在 Console 创建 `go-agent-naming-examples` 命名空间和
`AI_AGENT` 服务 `trpc.polaris.examples.monitoring.agent`，或用 `-namespace`、
`-agent-service` 覆盖。

## Pull（默认）或 Push

默认 Pull 模式在 `127.0.0.1:28081` 暴露指标：

```bash
curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
```

`-metrics-port` 可修改端口。SDK 每 15 秒封存并发布一个窗口，窗口内只包含本窗口发生的调用，
空闲窗口会移除序列；提问后等下一个窗口再抓取即可看到新数据。

改为 Push 时配置 Pushgateway：

```bash
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
go run ./examples/monitoring -mode push -question "深圳今天天气怎么样？"
```

Push 会按 `PUT /metrics/job/polaris-client/callee_instance_type/agent` 与 `.../mcp`
发送 v2 批次，请求头携带 v2 版本、SDK context ID、批次号和 UTC 完成分钟。
`-pushgateway-address` 可覆盖环境变量。`-config path/to/file.yaml` 直接加载显式 SDK
配置（本目录的 `pull.yaml` / `push.yaml`），并优先于 `-mode`。

Push v2 会设置 `pushGatewayBatchSemantics: true`。只能使用支持批次幂等和按完成
分钟聚合的 Polaris Pushgateway。标准 Pushgateway 即使返回 HTTP 200 或 202，也不
满足该契约。

## 确定性回放模式

未传入 `-question`、`-interactive`、`-chat-addr` 时，示例保持原有确定性行为，
不需要 LLM key。启动两个提供端后再运行主调端：

```bash
# 终端 1：Agent B
go run ./examples/a2a-agentcard/provider -role agent-b \
  -namespace go-agent-naming-examples \
  -service trpc.polaris.examples.monitoring.agent

# 终端 2：提供 get_weather 和 add 的 MCP Server
go run ./examples/mcp/server -service trpc.polaris.examples.monitoring.mcp

# 终端 3：主调端
go run ./examples/monitoring
```

每轮发起 1 次单次 A2A、1 次流式 A2A，以及 `get_weather`、`add` 两个 MCP Tool 调用。
`-trigger-addr 127.0.0.1:18080` 提供 `POST /trigger`，在同一个 SDK context 上重放一轮。
追加 `-config examples/monitoring/push.yaml` 与 `POLARIS_PUSHGATEWAY_ADDRESS` 可把确定性
调用改为 Push 上报。

用 `Ctrl+C` 停止主调端，停止两个提供端会反注册实例。确定性回放不注册服务。
监控集成套件使用 `-config` 运行该模式；自动断言、失败场景和当前 SDK 口径见
[监控集成测试](../../integration/monitoring/test.zh_CN.md)。

[English](README.md) | 中文

# A2A 和 MCP 调用监控

同一个主调进程通过北极星发现 Agent B 和 MCP Server，分别发起 A2A 单次、
流式调用和两个 MCP Tool 调用。只有主调端启用 `global.statReporter`。
不需要 LLM key。

## 启动服务

在仓库根目录执行。各终端设置 `POLARIS_SERVER`，开启鉴权时按现有示例
设置注册、发现和 Console token。北极星须支持 AgentCard 注册和 MCP Service Contract。
如果北极星不允许自动创建，先在 Console 创建 `go-agent-naming-examples`
命名空间和类型为 `AI_AGENT` 的 `trpc.polaris.examples.monitoring.agent`。
为准确核对调用次数，两个目标服务各只启动一个健康实例。

```bash
export POLARIS_SERVER=your-polaris-host

# 终端 1：Agent B
go run ./examples/a2a-agentcard/provider -role agent-b \
  -namespace go-agent-naming-examples \
  -service trpc.polaris.examples.monitoring.agent

# 终端 2：MCP Server，提供 get_weather 和 add
go run ./examples/mcp/server -service trpc.polaris.examples.monitoring.mcp
```

## Pull：核对指标

```bash
# 终端 3：主调端
go run ./examples/monitoring -config examples/monitoring/pull.yaml

# 终端 4：等主调端提示调用完成后轮询，看到首批样本时核对
curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
```

- A2A：`callee_instance_type="agent"`，`SendMessage`、`SendStreamingMessage`
  各 1 次成功。
- MCP：`callee_instance_type="mcp"`，`callee_method="tools/call"`。`get_weather`
  和 `add` 通过 `callee_tool` 各自成组，总数和成功数各为 1。
- `callee_instance` 使用北极星选中实例的 host:port。A2A 的北极星注册端口
  可以和 AgentCard 的 HTTP 端口不同。
- v2 输出七项指标：总数、成功数、4xx、5xx、总耗时、最大耗时和最小耗时。
  `upstream_rq_timeout` 是总耗时，三项耗时单位均为小数毫秒。示例周期为
  15 秒；取首批数据，后续空闲周期会移除样本。

## Push：确认推送成功

停止 Pull 主调端，在终端 3 配置实际可达的 Pushgateway 再重新启动：

```bash
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
go run ./examples/monitoring -config examples/monitoring/push.yaml
```

在网关侧确认 MCP 和 Agent 分别收到
`PUT /metrics/v2/job/polaris-client/callee_instance_type/mcp` 和
`PUT /metrics/v2/job/polaris-client/callee_instance_type/agent`。网关返回
HTTP 200 或 202，并在 `X-Polaris-Metrics-Accepted-Batch-ID` 中确认原批次号。
请求头包含 v2 版本、SDKContextID、批次号和 UTC 完成分钟。通过回执确认投递，
再查 Barad 核对聚合值。

两个模式均用 `Ctrl+C` 停止主调端，它不注册服务；SDK 退出时会尝试删除
v1 Push 分组。用 `Ctrl+C` 停止本轮两个提供端会反注册实例；如需删除
服务或 Service Contract，只清理本轮创建的两个 monitoring 服务。
自动断言、失败场景和当前 SDK 口径见
[监控集成测试](../../integration/monitoring/test.zh_CN.md)。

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

- A2A：`callee_instance_type="a2a"`，`SendMessage`、`SendStreamingMessage`
  各 1 次成功。
- MCP：`callee_instance_type="mcp"`，同一实例在同一周期内的两次成功
  调用合并为 `callee_method="tools/call"`，总数和成功数都是 2。
- `callee_instance` 使用北极星选中实例的 host:port。A2A 的北极星注册端口
  可以和 AgentCard 的 HTTP 端口不同。
- `upstream_rq_timeout` 是平均耗时、`upstream_rq_max_timeout` 是最大耗时，
  单位均为毫秒。示例周期为 15 秒；取首批数据，后续空闲周期会清零或移除样本。

## Push：确认推送成功

停止 Pull 主调端，在终端 3 配置实际可达的 Pushgateway 再重新启动：

```bash
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
go run ./examples/monitoring -config examples/monitoring/push.yaml
```

按主调端打印的 `instance` 在网关侧确认
`PUT /metrics/job/polaris-client/instance/<instance>` 返回 HTTP 200 或 202。
收到成功响应即可，指标值已在 Pull 路径验证，不需要查 Barad。只有业务
调用成功、客户端启动或未看到失败日志都不能当作 Push 成功。

两个模式均用 `Ctrl+C` 停止主调端，它不注册服务；SDK 退出时会尝试删除
自己的 Push 分组。用 `Ctrl+C` 停止本轮两个提供端会反注册实例；如需删除
服务或 Service Contract，只清理本轮创建的两个 monitoring 服务。
自动断言、失败场景和当前 SDK 口径见
[监控集成测试](../../integration/monitoring/test.zh_CN.md)。

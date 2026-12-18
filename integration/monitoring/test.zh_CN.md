[English](test.md) | 中文

# 调用监控集成测试

```bash
go test -race -count=1 -v ./integration/monitoring
# 分开运行
go test -v ./integration/monitoring -run '^TestPullCallMetrics$'
go test -v ./integration/monitoring -run '^TestPushCallMetrics$'
```

不需要 `POLARIS_SERVER`、外部网关或 LLM key。每个用例在进程内启动
Polaris SDK 自带的 gRPC mock 注册中心和两个回环 HTTP 服务，各使用独立的
随机端口和 SDK Context。注册中心预置 `monitoring-test/monitored-agent`
和 `monitoring-test/monitored-mcp`，各一个健康实例。主调端使用真实
`ConsumerAPI` 发现实例，通过 A2A Resolver 和 MCP Pool 调用，并经
真实 SDK Prometheus 插件导出调用结果。测试退出时关闭本轮资源，不在远端注册服务。

## Pull

举证方式：发起已知调用，轮询主调端真实的 `GET /metrics`，等待 SDK 聚合。

- A2A：两次单次成功、一次流式成功、一次 HTTP 403。
- MCP：两个不同 Tool 各成功一次，同一个 Tool 产生 HTTP 403、503 各一次，
  另有一次 HTTP 200 但 `isError=true` 的 Tool 执行失败。
- 精确得到 8 组序列：Agent 的 `SendMessage` 成功、`SendStreamingMessage` 成功和
  `SendMessage` 403；MCP 的 `search` 成功、`lookup` 成功、`search` 403、`search` 503
  和 `lookup` 工具错误。逐样本确认 `callee_tool` 标签键存在，Agent 值为空串。
- 合法 MCP Tool 名原样保留；空值、控制字符、超长和基数溢出名称在 Pool 单元测试中
  使用稳定聚合标签。
- 每组校验 namespace、service、instance、instance type、method、Tool、result、
  result code 和七项指标值。Agent 类型为 `agent`，MCP 保持
  `callee_method=tools/call`。
- 七项指标为 `upstream_rq_total`、`upstream_rq_success`、`upstream_rq_4xx`、
  `upstream_rq_5xx`、`upstream_rq_timeout`（总耗时）、`upstream_rq_max_timeout` 和
  `upstream_rq_min_timeout`。耗时按实际提交给 SDK 的纳秒值换算为小数毫秒。
- 发现、初始化和 `tools/list` 不得产生调用样本。
- 超过 1 MiB 的 Tasks 提交保持可发送，并有意不读取 HTTP 状态。

## Push

发起 A2A 和 MCP 调用，等待 SDK 定时向本地 Pushgateway 协议接收端发出
MCP 和 Agent 两个 v2 批次。路径分别为
`/metrics/job/polaris-client/callee_instance_type/mcp` 和
`/metrics/job/polaris-client/callee_instance_type/agent`。

- 解析请求头中的版本、SDKContextID、批次号和 UTC 完成分钟。
- 解析 Prometheus 0.0.4 Gauge 正文，核对七项指标、Tool 标签、服务和类型隔离。
- 接收端返回 HTTP 202，并在 `X-Polaris-Metrics-Accepted-Batch-ID` 中确认原批次号；
  空请求和退出时的 `DELETE` 都不算批次送达。
- 本地测试不验证生产网关、Barad、持久幂等、去重保留期或真实留存。

当前测试直接依赖官方
`github.com/polarismesh/polaris-go v1.8.1-0.20261218025301-613b84bd24c4`，
不再需要 `polaris-go` 的 `replace`。
真实服务联调见[监控示例](../../examples/monitoring/README.zh_CN.md)。

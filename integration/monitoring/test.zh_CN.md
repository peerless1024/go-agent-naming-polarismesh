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
- 精确核对命名空间、服务、实例、实例类型、方法、结果和返回码；不允许
  发现、初始化、列工具产生额外的调用样本。
- 每组校验 `upstream_rq_total`、`upstream_rq_success` 和平均、最大耗时。
  耗时使用实际提交给 SDK 的毫秒值做独立聚合，避免依赖本机调度的固定延迟值。

## Push

发起 A2A 和 MCP 调用，等待 SDK 定时向本地 Pushgateway 协议接收端发出
本 Context 的非空 `PUT /metrics/job/polaris-client/instance/<id>`。
接收端返回 HTTP 202 即通过；未收到、空请求或退出时的 `DELETE` 都不算。
本模式不复核指标值，不验证生产网关、Barad、去重或留存。

当前测试锁定 `polaris-go v1.8.0`：MCP 的两个 Tool 在同实例、同结果下
聚合为 `tools/call`；HTTP 错误从 `callee_result_code` 区分。
不覆盖尚未导出的 `callee_tool`、独立 4xx/5xx、最小值、P99 或新版 Push
分组。真实服务联调见[监控示例](../../examples/monitoring/README.zh_CN.md)。

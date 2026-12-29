[English](test.md) | 中文

# A2A v0.2.x 注册、发现、调用与 Pull 监控

## 测试函数

[e2e_test.go](e2e_test.go) 中的
`TestA2AV02RegistrationDiscoveryCallAndPullMonitoring`。

## 进程

| 进程 | 数量 | 作用 |
| --- | --- | --- |
| 预编译测试二进制 | 1 | 创建 Polaris Context、启动进程内 v0.2.5 JSON-RPC 服务、注册 Provider、通过 v0 客户端解析并校验 Pull 指标 |
| A2A v0.2.5 服务 | 进程内 | 在 loopback listener 上提供 AgentCard 和 `message/send` / `message/stream` JSON-RPC 方法 |
| Polaris | 外部 | 由 `POLARIS_SERVER` 指定，测试不会启动 Polaris 服务端 |

没有独立 Provider 或 Client 进程。注册、发现、v0 协议链路、完成观测和 Pull
导出都在同一个测试进程内完成。

## 服务

| 资源 | 值 |
| --- | --- |
| Namespace | 默认 `go-agent-naming-e2e` |
| 服务 | `gan-e2e-<run-id>-a2a-v0` |
| 类型 | `AI_AGENT` |
| 实例 | 1 个健康实例 |
| 实例 host | 可访问 Polaris 的本机 IP |
| 注册端口 | `1` |
| 实例版本 | `v1.0.0` |
| AgentCard schema | `0.3` |
| 接口协议 | `0.2.5` JSON-RPC |
| 业务 A2A 路径 | `/a2a` |

实例 metadata 保留 AgentCard schema `0.3`，接口声明 A2A 协议 `0.2.5`。
Resolver 必须根据该接口版本选择 v0 客户端。

## 调用关系

```text
v0 resolver
    │
    ├─► Polaris Discover ─► AI_AGENT instance
    │
    └─► AgentCard JSONRPC endpoint ─► 进程内 v0.2.5 服务
                                         │
                                         ├─► message/send
                                         └─► message/stream
```

## 用例

### [case 1.1 注册与发现]

操作：创建 AI_AGENT 服务，准备静态 AgentCard metadata，注册一个 Provider，
等待一个健康实例。

预期：实例包含三项 AgentCard metadata、schema `0.3`、接口协议 `0.2.5`、
版本 `v1.0.0`、注册端口 `1`，实例 protocol 为空。

### [case 1.2 v0 message/send]

操作：通过 `message/send` 发起一次直接消息、一次失败 Task 和一次 HTTP 403。

预期：直接消息返回 `v0|hello`；失败 Task 和 HTTP 403 仍各产生一次完成观测。

### [case 1.3 v0 message/stream]

操作：通过 `message/stream` 发起一次直接消息流和一次 HTTP 503 流建立请求。

预期：成功流返回 `v0|stream`；HTTP 503 仍产生一次完成观测。

### [case 1.4 Pull 监控]

操作：关闭 Resolver 以排空 Reporter，然后抓取 SDK Pull endpoint，直到目标
v2 窗口发布。

预期：5 组标签、35 个样本：

| 方法 | 结果 | Code | 总数 | 成功 | 4xx | 5xx |
| --- | --- | --- | --- | --- | --- | --- |
| `message/send` | success | `0` | 1 | 1 | 0 | 0 |
| `message/send` | fail | `-1` | 1 | 0 | 0 | 0 |
| `message/send` | fail | `403` | 1 | 0 | 1 | 0 |
| `message/stream` | success | `0` | 1 | 1 | 0 | 0 |
| `message/stream` | fail | `503` | 1 | 0 | 0 | 1 |

每组包含七项 v2 指标。测试使用进入 SDK 前捕获的完成值，核对总数、成功数、
4xx、5xx、总耗时、最大耗时和最小耗时。

## 本地连接真实 Polaris

该套件使用 Pull 模式，不依赖 Pushgateway：

```bash
POLARIS_SERVER=your-polaris-host \
go test -tags=integration -count=1 -v ./integration/a2a-v0
```

云端包包含 `a2a-v0.test`，使用相同环境运行：

```bash
POLARIS_SERVER=your-polaris-host \
integration/bin/linux-amd64/a2a-v0.test \
  -test.count=1 -test.v -test.timeout=10m
```

测试会创建并删除本次运行归属的服务。独立运行请使用新的
`POLARIS_E2E_RUN_ID`。

[English](test.md) | 中文

# A2A 注册、发现、流式调用与取消

## 测试函数

[e2e_test.go](e2e_test.go) 中的
`TestA2ARegistrationDiscoveryStreamingAndCancellation`。

## 拉起的进程

| 进程 | 数量 | 作用 |
| --- | --- | --- |
| 预构建测试二进制 | 1 | 创建 Polaris Context、启动进程内 A2A HTTP listener、注册 Provider、运行 Consumer 并执行断言 |
| A2A Server | 进程内 | 使用真实 HTTP handler 和 loopback listener，不启动独立 Provider 子进程 |
| Polaris | 外部 | 通过 `POLARIS_SERVER` 提供，测试不启动 Polaris Server |

该用例没有独立 Provider/Client 进程。A2A 业务服务和调用方都在测试进程内，
以便直接验证真实 A2A wire 行为。

## 注册的服务

| 资源 | 值 |
| --- | --- |
| Namespace | 默认 `go-agent-naming-e2e` |
| Service | `gan-e2e-<run-id>-a2a` |
| 类型 | `AI_AGENT` |
| 实例 | 1 个健康实例 |
| 实例 host | 本机访问北极星所用的 IP |
| Registration port | `1` |
| 实例 version | `v1.0.0` |
| 实例 protocol | 空 |
| Metadata | `ai-agent-name`、`ai-agent-card`、`ai-a2a-version=1.0` |
| A2A 业务端口 | 随机空闲端口 |
| A2A 路径 | `/a2a` |

服务在注册前通过 Console Service Writer 创建，用例结束后删除。

## 调用关系

```text
测试 Consumer Runtime
        │
        ├─► Polaris Discover ─► AI_AGENT 实例
        │
        └─► AgentCard JSONRPC endpoint ─► 进程内 A2A Server
                                             │
                                             └─► EchoAgent
                                                   │
        ◄──────────── A2A events ──────────────────┘
```

Consumer 从发现到的 AgentCard 选择 JSONRPC 接口，不使用
`instance.host:instance.port` 拼装业务地址。

## 用例

### [用例 1.1 注册与发现]

操作：创建 AI_AGENT 服务、准备 Runtime、通过 `go-naming-polarismesh`
注册实例，并等待健康实例。

预期：恰好一个健康实例，包含三个 AgentCard metadata、version
`v1.0.0`、registration port `1` 和空 protocol。

### [用例 1.2 单次调用]

操作：通过 Polaris 以 `JSONRPC` 绑定解析远端 Agent，并发送 `hello`。

预期：响应为 `echo|v1.0.0|hello`。

### [用例 1.3 流式调用]

操作：通过流式 A2A 路径发送 `stream`。

预期：事件流至少包含四个真实事件，最终文本包含流式结果。

### [用例 1.4 取消]

操作：启动持续输出的 `hold` 流，读取一个事件后取消 Run context。

预期：Provider 观察到取消（`Canceled > 0`），并在限定时间内回到
零活跃调用。

## 动态发现测试

[auto_discovery_e2e_test.go](auto_discovery_e2e_test.go) 中的
`TestA2AAutoDiscoverySearchInvalidationAndInvocation` 在同一轮运行中注册两个
AI_AGENT Provider，并直接驱动适配层工具。

| 资源 | 值 |
| --- | --- |
| Provider 服务 | `gan-e2e-<run-id>-auto-billing`、`gan-e2e-<run-id>-auto-order` |
| 协调者服务 | `gan-e2e-<run-id>-auto-coordinator`，不注册 |
| 实例 | 每个 Provider 一个健康实例 |
| 目录 | 真实 Polaris `SERVICES + SERVICE_TYPE_AI_AGENT` 查询 |
| A2A 调用 | 向选中 Provider 发送一次阻塞 JSON-RPC 请求 |

默认 `integration` 构建使用测试内的原始 gRPC 目录。使用
`integration,polaris_agent_discovery` 构建时，改为使用适配层真实的
`polaris-go` 目录 API，依赖版本由 `go.mod` 中固定的官方版本提供。目标
服务端必须支持 `SERVICES + SERVICE_TYPE_AI_AGENT`；返回微服务条目的旧服务端
会被识别为不支持，用例不会通过回退掩盖该能力缺失。

使用 `integration/cloud/verify-auto-discovery.sh` 可以只构建并运行这个真实 SDK
目录用例。该脚本同样适用于云端压缩包；包内存在
`a2a-auto-discovery.test` 时不需要 Go。

`integration/cloud/run-e2e.sh` 也会从 `a2a-auto-discovery.test` 运行该用例，
并在 `a2a.test` 中跳过同一用例。因此汇总真实服务验证会执行 SDK-backed
目录，同时不会重复运行 raw gRPC 目录版本。

运行器在 `integration/cloud/.logs/<run-id>-auto-discovery-run/` 中启动测试进程。
该进程的 stdout/stderr 和 Polaris SDK 日志写入 `log/`，已持久化的
LocalCache 数据写入 `polaris/`。运行器汇总日志仍写入
`integration/cloud/.logs/<run-id>-auto-discovery.log`。

### [用例 2.1 搜索与调用]

操作：按完整服务名搜索 billing 服务，再用不透明候选 ID 发送 `hello`。

预期：返回 billing 候选，阻塞 A2A 结果为 `echo|v1.0.0|hello`。

### [用例 2.2 候选失效]

操作：在同一根 invocation 中搜索 order 服务，再调用之前的 billing 候选 ID。

预期：旧 ID 返回 `candidate_expired`，order 候选保持有效。

### [用例 2.3 跳数限制与懒加载 SubAgent]

操作：在 hop 3、max 3 时调用；随后在新的根 invocation 中发现懒加载
SubAgent，并运行选中的 order Agent。

预期：跳数受限调用返回 `hop_limit_exceeded`；懒加载 SubAgent 复核后返回
`echo|v1.0.0|hello`。第二个 Provider 的实例进入 Consumer 缓存前，懒加载
运行会按限定间隔重试。

## 动态 Skill 挂载

[dynamic_skill_e2e_test.go](dynamic_skill_e2e_test.go) 中的
`TestDynamicSkillMountAfterRegistration` 是 `a2a/dynamic_skill` 真实用例：

1. 创建 AI_AGENT 服务 `gan-e2e-<run-id>-a2a-dynamic-skill-agent`，并复用
   `integration/cloud/fixtures.sh` 准备或外部提供的共享 Skill。
2. Runtime 以 `SkillModeMounted` 启动，初始没有挂载；`/skill-list` 返回
   `No skills`。
3. 实例注册后，通过 Console `AgentAPI.MountSkills` 挂载该共享 Skill；归属
   状态保存在云端 `fixtures.json`，用例本身不创建或删除 Skill。
4. 不重启 Runtime，周期刷新后 `/skill-list` 和 `/skill <name>` 返回名称与
   发布正文，且实例 ID、host、注册端口和业务端口均保持不变。

该用例覆盖与 LangGraph/AgentScope `a2a/dynamic_skill` 相同的真实挂载语义。

## 验证方式

测试断言：

- `ai-agent-name`、`ai-agent-card` 和 `ai-a2a-version=1.0`。
- 实例 version `v1.0.0`、registration port `1`、空 protocol。
- 通过 Polaris 成功发现 AgentCard。
- 单次调用返回精确结果。
- 流式输出和事件数量。
- Provider 取消计数和活跃调用清理。
- 动态目录搜索、不透明候选失效、只调用选中目标、跳数限制拒绝和懒加载
  SubAgent 执行。

## 清理

Provider 在 `t.Cleanup` 中反注册，AI_AGENT 服务被删除；共享 Skill fixture
由云端 `run-e2e.sh` 或 `cleanup.sh --delete-services` 清理，共享 namespace
保留。`--retain` 时进程、服务和共享 Skill 保持到显式清理。

## 运行

```bash
make -C integration build
POLARIS_SERVER=your-polaris-host \
  POLARIS_SKILL_NAME=<shared-skill-name> \
  POLARIS_SKILL_VERSION=<active-version> \
  "integration/bin/$(go env GOOS)-$(go env GOARCH)/a2a.test" \
  -test.count=1 -test.v -test.timeout=10m

# 真实 polaris-go AgentDiscoveryAPI：
bash integration/cloud/verify-auto-discovery.sh \
  --server=your-polaris-host
```

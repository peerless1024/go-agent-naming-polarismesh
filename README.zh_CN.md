# tRPC-Agent-Go 接入北极星 AI Registry

[English](README.md) | [简体中文](README.zh_CN.md)

`trpc-agent-naming-polarismesh` 负责把 tRPC-Agent-Go 接入北极星 AI Registry。
它生成并冻结 A2A AgentCard，通过 `go-naming-polarismesh` 注入实例 metadata，
装配 Skill Repository，解析健康 A2A 实例、创建 A2A Client，并可选适配 MCP
Server、Service Contract、Client Pool 和 Watch。

职责边界：

- `polaris-go` 负责北极星协议、AI Agent 模型和 Skill 传输。
- `go-naming-polarismesh` 负责实例注册、心跳、服务发现和治理。
- 本仓库只负责 tRPC-Agent-Go 适配、AgentCard、Skill 装配和 A2A 生命周期。

## 目录结构

代码按领域分包，结构参考 `trpc-agent-go`：

- `agent/`：Runtime、生命周期、Option 和 Provider 集成。
- `agentapi/`：适配层自有的 AI Agent 服务管理 API，通过 Console 实现。
- `agentcard/`：A2A AgentCard 构建、校验和 metadata 编码。
- `config/`：适配层配置和 Skill 引用。
- `naming/`：北极星发现、粘性选择和 A2A Client 解析。
- `skill/`：Skill 安装与可执行 Repository 装配。
- `mcp/`：可选 MCP metadata、Service Contract、Client Pool 和 Watcher。
- `server/a2a/`：A2A Server 构建。
- `internal/`：错误、指标和测试工具。
- 根包：面向领域包的轻量兼容 facade。

根包保留 `trpcagentpolaris.New(...)` 等兼容入口，便于已有调用方平滑迁移；新代码建议直接引用领域包。

## 环境要求

- Go 1.21 或更新版本
- tRPC-Agent-Go v1.13.0 或更新版本
- tRPC-Go v1.1.0 或更新版本
- A2A 0.2.x 与 A2A v1，对应 `trpc-a2a-go` / `trpc-a2a-go/v2`
- 支持动态 `MetadataProvider` 的 `go-naming-polarismesh`
- 使用可选 `mcp/` 包时需要 `trpc-mcp-go` v0.0.21-0.20261216110200-917cbba41c25

## Provider

必须在 tRPC Server `Serve` 前完成 `Prepare`：

```go
import (
	polarisagent "trpc.group/trpc-go/trpc-agent-naming-polarismesh/agent"
	polarisconfig "trpc.group/trpc-go/trpc-agent-naming-polarismesh/config"
)

config := polarisconfig.DefaultConfig()
config.Namespace = "Production"
config.ServiceName = "customer-agent"
config.AgentName = "customer-agent"
config.AgentVersion = "1.2.3"
config.AdvertiseHost = "127.0.0.1"
config.AdvertisePort = 18080
config.RegistrationPort = 1
config.A2APath = "/a2a"
config.A2AVersion = polarisconfig.A2AVersionV10

runtime, err := polarisagent.New(
	polarisagent.WithConfig(config),
	polarisagent.WithSDKContext(registry.SDKContext()),
)
if err != nil {
	return err
}
if err := runtime.Prepare(ctx); err != nil {
	return err
}
defer runtime.Close(ctx)

// 只有 Prepare 成功后才启动 tRPC Server Serve。
```

`Prepare` 会写入以下实例 metadata：

```text
ai-agent-name  = <服务名>
ai-agent-card  = <完整 A2A AgentCard JSON>
ai-a2a-version = 0.3 | 1.0
```

适配层负责维护这三个 AgentCard 元数据键。当 `polaris-go` 把结构化实例字段提升到
`Instance.GetMetadata()` 时，校验和解析也会接受 `version`、`region`、`zone`
和 `campus`。这些字段属于平台元数据，不是额外的 AgentCard 契约键；其他未知键
仍会被拒绝。

实例 host 和 version 来自 AgentCard；实例 port 使用 `RegistrationPort`
（默认 `1`），protocol 固定为空。即使卡片同时声明 JSON-RPC、HTTP+JSON 和
gRPC interface，也只生成一个实例。所有 interface 必须使用同一 IP；业务
interface 端口不会被 registration port 覆盖。

`Prepare` 安装完整 host/port/version/protocol/metadata provider，go-naming 每次
注册只读取一次。应用只需要提供 TTL 等通用生命周期配置。`RegistrationSnapshot()`
用于检查或显式集成，其中 `SetProtocol=true` 明确清空实例 protocol。
go-naming 不再解析 AgentCard 或执行 AI 业务规则。
`UpdateAgentCard` 与 `UpdateAgentCardJSON` 只有新卡片完整校验通过才整体替换；
失败时保留上一份完整快照。

静态实例 metadata 必须直接使用三个标准 AgentCard 键：

```go
runtime, err := polarisagent.New(
    polarisagent.WithService("Development", "customer-agent"),
    polarisagent.WithAgentInstanceMetadata("1.0", metadata),
)
```

从 naming YAML 删除 Card metadata 和 `registration_port`，改为扩展层的
`WithRegistrationPort`（默认 `1`，范围 `1..65535`）。新 metadata 必须有
`ai-a2a-version`，并且只使用三个标准 AgentCard 元数据键；Card JSON 字节保持
不变。多 Card 来源、静态冲突和框架配置冲突在注册前失败，naming 仍是实例注册、
心跳和反注册的唯一 owner。

如果当前 tRPC 进程已经初始化 `go-naming-polarismesh`，Runtime 可以显式复用注册侧
SDKContext：

```go
sdkContext, ok := polarisagent.SDKContextFromFramework("customer-agent")
if !ok {
	return errors.New("polaris registry context is not available")
}
```

适配层不直接注册实例，也不会在 `Close` 时反注册由 tRPC 管理的实例。通过
`WithSDKContext` 传入的 SDKContext 属于调用方，适配层不会销毁它。

## A2A Server

```go
import polarisa2a "trpc.group/trpc-go/trpc-agent-naming-polarismesh/server/a2a"

a2aServer, err := polarisa2a.NewA2AServer(runtime, agentRunner)
if err != nil {
	return err
}
// Start 阻塞到退出；应用退出处理在 Start 开始后调用
// a2aServer.Stop(shutdownCtx)。
if err := a2aServer.Start("127.0.0.1:18080"); err != nil {
	return err
}
```

构建入口本身不启动监听器。使用 `Start` 时只在启动后调用 `Stop`；直接挂载 Handler
时，由应用拥有 HTTP Server 和 TaskManager 的关闭流程，完整范例见 examples。
Runtime 不会关闭借用的 SDKContext。

## Consumer

```go
runtime, err := polarisagent.New(
	polarisagent.WithSDKContext(sdkContext),
	polarisagent.WithService("Production", "customer-agent"),
)
if err != nil {
	return err
}
if err := runtime.Prepare(ctx); err != nil {
	return err
}
defer runtime.Close(ctx)

remoteAgent, err := runtime.NewRemoteAgentWithBinding(ctx, "tenant-a", "JSONRPC")
```

Resolver 会过滤不健康和被隔离的实例，按 `ai-a2a-version` 分别解析 0.3/1.0
AgentCard，校验 interface host 与实例 IP 一致，并按调用方 key 保持粘性。
调用方传入的 `protocolBinding` 用于选择卡片 interface，不再用实例 port 拼接
业务地址。只有北极星发现失败时才回退到最近一次成功解析的 AgentCard，回退结果
同样会绑定到本次请求的 interface。Resolver 的回退、粘性 caller 和候选实例状态
按协议 binding 隔离。坏实例和卡片回退都会记录 tRPC metrics 与日志。
已经向调用方输出流式事件后，适配层不会静默切换实例重试。
实例发现及服务 Skill 读取显式关闭借用 SDK 的重试，并传入单次剩余预算。
同步 SDK 操作仍不能强制中断，调用前后都会检查取消状态。

自定义 A2A options 通过 `naming.RemoteAgentOptionsFactory` 提供。构建期间发现快照变化时，
适配层丢弃旧构建并最多尝试三次，工厂必须可重复调用；空集或永久错误不会安装旧客户端。每次工厂调用
必须独立持有会被修改的客户端配置；可以复用线程安全的 Transport，但在应用
`WithTimeout` 等选项前要创建新的 `http.Client`。不同 remote Agent 可能并发调用
工厂；工厂的 context 只用于构造预算，不代表后续请求的生命周期。
同一张卡片复用客户端，卡片更新不会等待旧事件流，旧流仍使用原实例。
调用方需要持续消费事件 channel，或取消该次 Run 的 context。

```go
remoteAgent, err := runtime.NewRemoteAgent(ctx, "tenant-a",
	func(ctx context.Context) ([]a2aagent.Option, error) {
		return []a2aagent.Option{
			a2aagent.WithA2AClientExtraOptions(
				a2aclient.WithHTTPClient(&http.Client{Transport: http.DefaultTransport}),
				a2aclient.WithTimeout(30 * time.Second),
			),
		}, nil
	},
)
```

该示例使用 `net/http`、`time`、
`trpc.group/trpc-go/trpc-agent-go/agent/a2aagent/v1` 和
`trpc.group/trpc-go/trpc-a2a-go/v2/client`。尚未发布的适配层 API 将直接传入
可变 options 的方式调整为工厂，默认不传 options 的调用方式保持一致。

`NewRemoteAgent` 和 `NewRemoteAgentWithBinding` 只接受 A2A 1.0 的 option factory。
如果选中 A2A 0.2.x 接口且传入了非空 v1 factory，构造会返回
`ErrProtocolOptionsMismatch`，不会静默忽略这些 options。需要配置 A2A 0.2.x
客户端时，使用 `NewRemoteAgentWithBindingAndProtocolOptions` 与
`RemoteAgentProtocolOptions{V0: ...}` 及 `RemoteAgentV0OptionsFactory`；
只会调用与选中线协议版本匹配的 factory 列表。

## 动态发现 Agent

`Runtime.NewAutoDiscovery` 创建 `discover_agents` 和 `invoke_agent` 两个工具。
自动发现默认关闭，因此设置 `autoDiscovery.enabled` 前返回的工具列表为空。

```yaml
autoDiscovery:
  enabled: false
  namespaces: []  # 空列表使用当前 Agent 的 namespace
  maxCandidates: 10
  maxHops: 3
```

Go 首版只接受空命名空间列表或当前命名空间。`maxCandidates` 范围为
`1..10`，`maxHops` 范围为 `1..5`。

```go
cfg.AutoDiscovery.Enabled = true
runtime, err := polarisagent.New(
	polarisagent.WithConfig(cfg),
	polarisagent.WithSDKContext(sdkContext),
)
if err != nil {
	return err
}
if err := runtime.Prepare(ctx); err != nil {
	return err
}
discovery, err := runtime.NewAutoDiscovery()
if err != nil {
	return err
}
coordinator := llmagent.New(
	"coordinator",
	llmagent.WithModel(modelInstance),
	llmagent.WithTools(discovery.Tools()),
	llmagent.WithToolFilter(discovery.ToolFilter()),
	llmagent.WithAgentCallbacks(frameworkagent.NewCallbacks().RegisterBeforeAgent(discovery.BeforeAgent)),
)
```

候选 ID 是不透明值，并限定在一次根运行内。新的搜索会使上一批 ID 失效。
尚未发起远程调用的在途调用也会在发起前再次核对候选代次。调用时会重新核对
选中的目录条目，只查询该服务，检查实例原始命名空间和服务名，拒绝名称不一致的 AgentCard，排除推空保护
实例，再发送一次阻塞的 A2A 1.0 请求。
`BeforeAgent` 在 Runner 为工具创建调用视图前初始化候选池。需要 handoff 时，
在请求专属协调者的回调中调用 `DiscoverSubAgents` 并装入懒加载 SubAgent。

`WithStaticTargetMatcher` 既隐藏两个工具，也会拒绝同一静态命中运行中的
工具直接调用和 `DiscoverSubAgents`。默认调用器使用
`PolarisRequestTimeout` 限制目录查询、静态回退、实例解析与 A2A 调用的总
耗时，将单次 A2A 响应体限制为 4 MiB，并在自定义客户端选项之后强制应用
已校验的协议绑定和租户。

当前服务端目录只返回命名空间、名称、类型和 metadata。在发布契约补齐前，
候选描述、Skills 和 `agentCardUrl` 保持为空。选中实例提供本次调用使用的
已校验 AgentCard。

真实 Polaris 目录适配使用 `polaris_agent_discovery` 构建标签。当前分支依赖的
官方 Polaris SDK 同时包含 Agent 发现（polarismesh/polaris-go#301）、调用监控
（polarismesh/polaris-go#302）、Agent 目录本地缓存刷新
（polarismesh/polaris-go#305），以及移除 v2 Push 批次语义开关的改动
（polarismesh/polaris-go#306，已合入 main）。固定的 A2A 客户端版本提供调用
完成回调。根模块直接依赖官方主分支版本，不使用 `replace`；使用 v2 Push
（`type: push` 且 `reportVersion: 2`）的下游需要依赖包含 #306 的官方版本或
更新版本。

```go
require github.com/polarismesh/polaris-go v1.8.1-0.20261225024342-65bb1dc0bee5
require trpc.group/trpc-go/trpc-a2a-go v0.2.6-0.20261222072737-6fc6f4694d08
require trpc.group/trpc-go/trpc-a2a-go/v2 v2.0.0-alpha.3.0.20261222072755-7b424481427c
```

`integration/downstream-consumer` 是独立模块，同样直接依赖上述官方版本，
不使用 `replace`。CI 会分别构建默认模式和
`polaris_agent_discovery` 模式。内置 polaris-go Agent 目录使用 SDKContext 的
`global.serverConnector.token` 鉴权并走本地缓存（polarismesh/polaris-go#305）。
`WithCatalogToken` / `WithCatalogContext` 仍可用于自定义目录和
`naming.ContextInstanceLister`；传给内置 SDK 目录的 catalog token 必须省略或与
SDKContext token 一致，否则返回 `ErrCodeAPIInvalidArgument`。现有
`ConsumerAPI.GetInstances` 没有 Context，调用方凭证需要
`naming.ContextInstanceLister` 通过 `CatalogTokenFromContext` 获取并使用本次
凭证；默认 lister 使用 SDKContext token。目录响应带有非 Agent 条目时，SDK 返回
不支持 Agent 目录。

能够继续委派的接收端应安装带上游校验器的
`server/a2a.WithChainContext`。完整用法见
[动态发现示例](examples/a2a-auto-discovery/README.zh_CN.md)。

## Skill

Skill 支持三种加载模式：

| 模式 | 行为 |
| --- | --- |
| `names` | 只安装显式 `SkillRefs`，跳过 published List。 |
| `published` | 按 list/max 限制分页查询 published Skill，并安装每个 active version。 |
| `mounted` | 读取 AI Agent 服务 `extended_metadata` 中的 `namespace:name` 引用。 |

`DefaultConfig` 中 `MountSkillsReplace` 默认为 true：替换挂载与安装都只使用
显式引用，空列表可以清空旧引用。merge 挂载只提交本次显式配置的 ID、name 和
version；显式配置已有 ID 会按 Polaris Writer 的完整对象更新语义替换其摘要，
未提及的 ID 保留最新 Console 数据。merge 与 `UseServiceSkills` 同时开启时，
安装集合来自挂载操作返回的服务。每个包必须只暴露选中的 `SKILL.md`，且入口
名称与对应引用一致。挂载会修改服务数据，后续安装失败不会自动回滚该写入。

```go
config.SkillCacheDir = "./var/polaris-skills"
config.SkillMode = polarisconfig.SkillModeMounted
config.SkillRefs = []polarisconfig.SkillRef{
	{Namespace: "Production", Name: "weather", Version: "1.0.0"},
}
config.UseServiceSkills = true
config.MountSkills = true
```

显式 `SkillRefs` 优先于服务级引用，最终按 `namespace:name@version` 去重并稳定
排序。安装结果必须位于缓存目录内且包含 `SKILL.md`，随后才会构建
`skill.Repository`。Repository 只包含本次安装选中的 Skill，不会加载缓存目录中的
历史版本或未选择资产。
published Skill 查询和安装会遵守剩余加载或刷新 deadline；由 Runtime 创建的
SDK Context 也会将 Skill message/download 超时对齐到 `PolarisRequestTimeout`。

`SkillListRefresh` 可周期刷新 published/mounted Repository，刷新成功后原子替换
完整快照，失败则保留上一份。`SkillFailureThreshold`、`SkillListLimit`、
`SkillMaxSkills` 和 `SkillCacheMaxAge` 分别限制单项失败、分页、容量和陈旧缓存修复。

可运行示例见 [`examples/skill`](examples/skill)：`agent` 显式安装 `names`
引用并通过 LLM `skill_load` 加载；`dynamic-agent` 以 `mounted` 模式启动且初始没有
Skill，注册后在 Console 或通过 `AgentAPI` 给 `AI_AGENT` 服务挂载 Skill，Runtime
周期刷新即可热生效，无需重启。

## MCP

可选 `mcp/` 包负责 `trpc-mcp-go` 适配，不把 MCP 框架类型下沉到根包或
`polaris-go`。

- `PrepareServer` 构建并校验 `mcp-server-name`、`mcp-protocol-version`
  和 transport endpoint path。
- `PreparedServer.WrapRegistry` 在实例注册成功后连接本机 MCP 路由，采集启动时的
  Tools、Resources 和 Prompts，再写入北极星。用 `PrepareRegistryConfig` 配置单个
  静态 endpoint，在创建 SDKContext 前开启 `provider.reportServiceContractEnable`，
  并在调用 `Register` 前启动 MCP 监听。传入为该 endpoint 新建的 Registry。
  `WrapRegistry` 会包装 `base.Provider`，校验合并动态 metadata 后的实际注册请求。
  用返回的 Registry 注册和反注册。空目录会跳过上报，保留已有契约。
- `fail-fast` 是默认策略。采集或上报出错时，包装器尝试反注册实例，再把错误交给
  启动入口。示例使用 `warn`，记录失败并继续服务。同一服务的同一个契约版本由一个
  实例上报即可。
- `CollectContract` 也可以手动读取服务器声明的能力。契约类型为 `mcp`，Tool、
  Resource、Prompt 对应 Feature 类型 `101/102/103`。通过
  `ProviderAPI.ReportServiceContract` 上报，通过 `ConsumerAPI.GetServiceContract` 查询。
- `NewClient` 支持 SSE 与 Streamable HTTP；`NewStdioClient` 只做本地连接，
  不注册网络实例。
- `Pool`/`Watcher` 为每个健康实例维护已初始化 Client，识别 endpoint、path 和
  protocol 替换，并把调用结果按 `InstanceTypeMCP` 上报。

自动上报使用 `go.mod` 指定的上游 `trpc-mcp-go` 读取原始 Tool 声明并清理会话。
工具根级 Schema 按 MCP 协议要求校验对象类型，嵌套定义原样保留。Resource 展示名
重复时，Polaris 使用由 URI 生成的名称区分，原始名称和 URI 保留在各条资源的 JSON 中。

Streamable HTTP 初始化失败时会尽力清理会话。初始化超时后，清理可能在
`NewClient` 返回后完成。

适配层 Client 保留初始化能力。外部 Connector 在采集契约前必须实现
`ServerCapabilitiesProvider`，或通过 `Config.ServerCapabilities` 提供真实的
初始化能力；已声明能力的调用错误仍返回失败。

每个 Connector 的操作串行执行，排队支持取消且计入 `Timeout`。适配层禁用
Streamable HTTP 独立的 GET SSE 连接，POST SSE 响应及旧版 SSE 传输仍受支持。
自定义 Streamable HTTP Pool factory 必须
返回适配层 `NewClient` 或其他并发安全 Connector，不能返回裸的
`trpc-mcp-go.Client`。
自定义 Connector 必须遵循请求 context，并同步其后台任务。同步 notification
回调中需要向同一 Connector 发起请求时，应交给队列异步执行，不能在当前请求
内部等待新请求完成。

当前 Polaris 的 `service_contract_detail.method` 仍是 `VARCHAR(32)`。超过长度限制的
MCP notification 名称不会截断或作为非法 InterfaceDescriptor 上报，而是保留在
Service Contract JSON 的 `notifications` 字段中；核心 request method 仍写入服务端
interface 表。

## 调用监控

- **Agent 调 Agent**。Resolver 使用 `ConsumerAPI` 时，按选中的北极星实例上报
  `SendMessage` 和 `SendStreamingMessage` 的完成结果。自定义 lister 可实现
  `UpdateServiceCallResult`，也可通过 `ResolverOptions.Reporter` 指定上报器。
  启用后由 Resolver 注册 A2A 完成回调。等待输入或认证、已提交及取消记为 `unknown`。
- **Agent 调 MCP**。将 `PoolConfig.Reporter` 设为 `ConsumerAPI`。选中实例后每次
  `CallTool` 上报一次。`PoolConfig.OnCallCompletion` 可取得 Tool 名、注册入口路径、
  完成时间和最后一次 Tool POST 尝试的 HTTP 状态。适配器从请求 context 获取 MCP 方法，
  支持大请求和 Tasks 模式（`WithTasks`）的提交，排除 `tasks/get` 轮询和重定向后的 GET。
  Tasks 提交仍不可重放。请求没有收到响应，或自定义 handler 或 Connector 绕开 HTTP
  观测时，状态记为 `0`。空值、含控制字符、非法 UTF-8 或超长名称归一为
  `__invalid__`。单个 Pool 超过 1024 个不同名称后，新名称归一为 `__overflow__`。
  合法名称去除开头的反斜杠后与占位值相同时，指标标签会加一个前导反斜杠。
  `ToolCallCompletion.ToolName` 保留原值。

每个 Resolver 和 Pool 各用一个后台 worker 向 Reporter 提交结果。队列最多等待
256 条，满时丢弃新样本。Reporter 返回错误或样本被丢弃时会限频告警。
`PoolConfig.OnCallCompletion` 仍在调用中同步执行。请先关闭 Resolver 和 Pool，再销毁
SDKContext。各自的 `Close` 最多等一秒发送已接受的样本，超时后丢弃剩余队列。
已经开始的 Reporter 调用可能在关闭后结束。Resolver 停止接收样本后才完成的 A2A
调用仍正常交付业务结果。

在北极星 SDK 配置中启用 `global.statReporter` 以导出指标，并将 Prometheus
上报器的 `reportVersion` 设为 `2`（Pull 与 Push 共用）。推送到 Pushgateway 时
再将上报器配置为 `push` 模式。SDK 导出七项服务调用指标：调用量、成功量、4xx、5xx、
总耗时、最大耗时和最小耗时，耗时使用小数毫秒。MCP 保持 `callee_method=tools/call`
并增加 `callee_tool`；Agent 样本使用 `callee_instance_type=agent`，Tool 标签为空。

可运行的完整示例见 [`examples/monitoring`](examples/monitoring/README.zh_CN.md)：
提问模式配置 LLM API Key 后，通过向 Agent 提问驱动 MCP Tool 调用，同时上报两类调用监控，
默认 Pull，可切换为 Push。

Push 模式下 MCP 和 Agent 分别使用
`/metrics/job/polaris-client/callee_instance_type/{mcp,agent}` 路径。每个固定批次
携带 v2 版本、SDKContextID、批次号和 UTC 完成分钟请求头。SDK 将 HTTP 200 或 202
视为接收成功。持久化、跨副本去重和 Barad 聚合由网关侧负责。普通微服务、限流和
熔断指标继续使用 v1 实例路径。

## 北极星 API

Runtime 使用同一个借用的 SDKContext 创建本仓库的本地 `AgentAPI` 和 `polaris-go` 的
`SkillAPI`。默认 Agent 服务读取通过 ConsumerAPI 获取服务与挂载 Skill metadata，
不要求 Console。Service Contract 上报走 ProviderAPI，查询走 ConsumerAPI；
Core 不提供 `ServiceAdminAPI`、`AgentAPI` 或 `MCPAPI`。

`WithAgentAPI` 和 `WithSkillAPI` 可用于自定义实现和隔离测试，生产调用通常只需
提供 `WithSDKContext`。

可选服务写入须显式配置扩展层 API：

```go
agentAPI := agentapi.NewByContext(sdkCtx,
    agentapi.WithConsole([]string{"http://127.0.0.1:8090"}, consoleToken, 5*time.Second),
)
defer agentAPI.Destroy()
```

启用 `EnsureService` 时通过 `agent.WithAgentAPI` 注入。没有 Console 时写入返回
`ErrCodeServiceWriteUnsupported`，经 go-naming 注册实例仍然可用。Console 请求模型、
配置和 HTTP 实现归本扩展层；Destroy 只关闭扩展层资源，不销毁借用的 SDKContext。
清空最后一个 Skill 仍依赖 Polaris `v2.2.0.0` 或更新版本支持显式空
extended metadata。

## 生命周期

```text
New -> Prepare -> Serve -> 停止服务 -> Runtime.Close
```

- `Prepare` 和 `Close` 均幂等。
- `Prepare` 前或 `Close` 后调用业务方法会返回明确错误。
- `WithSDKContext` 传入的 SDKContext 由调用方持有，适配层不会销毁。
- 适配层不注册、不反注册实例。

## 开发

A2A 调用完成观测、MCP 请求方法 context 以及 polaris-go v2 Push 兼容性修复
（polarismesh/polaris-go#306，已合入 main）都包含在 `require` 指定的官方上游
版本中，根模块和 `integration/downstream-consumer` 均不使用 `replace`。
更新依赖后分别在根模块和 `integration/downstream-consumer` 中执行 `go mod tidy`，
并用 `go mod tidy -diff` 验证。Push 联调需同时使用支持该协议的 v2 网关。

通用 naming 适配层固定为 `trpc-naming-polarismesh v1.1.0`，不使用本地路径 replace。

```bash
go test -race -count=1 ./...
go vet ./...
golangci-lint run ./...
```

## 可运行示例

示例沿用 `trpc-agent-go` 的运行方式：真实的 Agent Runner 和真实北极星
AI Registry，每个角色使用 LLM Agent 或确定性 Agent。

| 示例 | 展示内容 | 是否需要 LLM key |
| --- | --- | --- |
| [examples/a2a](examples/a2a) | AgentCard 注册、北极星发现、A2A 单次与流式调用 | 需要 |
| [examples/mcp](examples/mcp) | MCP metadata、Service Contract、发现和工具调用 | 需要 |
| [examples/skill](examples/skill) | 发布 Skill；`agent` 使用 LLM `skill_load` 加载，`dynamic-agent` 无需 LLM，在注册后挂载 Skill 并动态热加载 | `agent` 需要；`dynamic-agent` 不需要 |
| [examples/a2a-agentcard](examples/a2a-agentcard) | 已注册 Agent A 调用两个版本的 Agent B | 不需要 |
| [examples/a2a-auto-discovery](examples/a2a-auto-discovery) | LLM 协调者搜索 Agent 目录并调用选中的 A2A Agent | 需要 |
| [examples/monitoring](examples/monitoring/README.zh_CN.md) | 确定性回放或通过 LLM Agent 提问产生 A2A、MCP 调用监控；默认 Pull，可切 Push | 可选 |

`a2a`、`mcp`、`skill/agent`、`a2a-auto-discovery` 以及 monitoring 提问模式需要
一个 OpenAI 兼容的模型服务；`skill/dynamic-agent` 和 monitoring 的确定性回放
不需要 LLM key。所有示例运行时都必须提供北极星地址。
提供端示例和 `examples/monitoring` 提供支持 `--dry-run`、`--force` 和
`--delete-service` 的 `cleanup.sh`；Skill 清理脚本会同时删除两个 Skill Agent
服务和已发布 Skill。monitoring 提问模式会注册 `AI_AGENT` 服务，确定性回放不注册资源。
`a2a-agentcard` Provider 默认验证北极星 AI 注册中心的 AgentCard 1.0/0.3
多协议增强；显式设置 `-role agent-a|agent-b` 才进入多版本调用流程。

## 完整集成测试

[监控套件](integration/monitoring/test.zh_CN.md) 只使用本地回环，Pull 验证指标，
Push 验证接收端成功接收。

`integration/` 提供 A2A、A2A 0.2.x、动态 Agent 发现、MCP、Skill（published 安装
与 mounted 动态刷新）以及已注册 `a2a-agentcard` 链路的真实服务套件。测试使用
确定性或脚本化模型，不需要 LLM key。北极星地址必须通过 `POLARIS_SERVER` 提供；
Discovery、Console、Skill 端口默认分别为 8091、8090、8094。测试使用隔离的
`go-agent-naming-e2e` namespace 和逐轮唯一资源名。

```bash
export POLARIS_SERVER=your-polaris-host
bash integration/cloud/run-e2e.sh
```

`run-e2e.sh` 先运行套件，再执行真实监控验证：默认以 Push 模式推送到
`http://$POLARIS_SERVER:9091`；`--monitoring-mode=pull` 改为 Pull 指标内容验证，
`--monitoring-mode=none` 跳过监控；网关不在默认地址时使用
`--pushgateway-address`。

每个测试创建带 run ID 的独占服务，并在 `t.Cleanup` 中只反注册、删除自己的
服务；所有 Skill 用例复用云端 `integration/cloud/fixtures.sh` 准备的一份共享
Skill，不再逐用例创建发布。共享 namespace 保留。套件说明和环境变量见
[集成测试说明](integration/README.zh_CN.md)，云部署脚本与说明统一位于
[`integration/cloud/`](integration/cloud/README.zh_CN.md)。

测试进程被中断时，可用 [`integration/cloud/cleanup.sh`](integration/cloud/cleanup.sh)
按 run ID 清理资源。

同一套 integration 代码可通过 `integration/cloud/build-package.sh` 生成云测试包，
云端脚本、fixture、打包和清理物料均集中在 `integration/cloud/`；
`make -C integration package TARGET=linux/amd64` 会先构建全部测试和 example
二进制再打包，云端无需安装 Go。上传、执行和清理由云环境负责，token 不进入
部署包。

## 许可证

Copyright (C) 2026 Tencent. All rights reserved.

采用 [Apache License 2.0](LICENSE)。

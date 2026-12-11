[English](README.md) | 中文

# 动态发现 A2A Agent

这个协调者向 LLM 暴露 `discover_agents` 和 `invoke_agent`。它查询 Polaris
AI Agent 目录，为一次根运行保存不透明候选 ID，复核选中的候选，解析一个健康
实例，再发送一次阻塞的 A2A 1.0 请求。

当前目录契约只返回命名空间、服务名、类型和 metadata。在发布契约补齐前，
候选的描述、Skills 和 `agentCardUrl` 保持为空。选中实例仍提供经过校验的
AgentCard 用于 A2A 调用。

## 构建

真实 Polaris 目录集成放在 `polaris_agent_discovery` 构建标签后，因此当前
分支仍可使用已发布的 `polaris-go v1.8.0` API 构建。运行时需要使用暴露
`NewAgentDiscoveryAPIByContext` 的 `polaris-go` 版本。

```bash
go run -tags=polaris_agent_discovery ./examples/a2a-auto-discovery/coordinator \
  --server "$POLARIS_SERVER" \
  --namespace go-agent-naming-examples \
  --service trpc.polaris.examples.coordinator \
  --query "查找一个可以处理退款的 Agent"
```

先启动一个或多个已注册的 A2A Provider，例如
`examples/a2a/provider`。协调者不注册 Polaris 服务，不需要清理脚本。

## 配置

```yaml
autoDiscovery:
  enabled: false
  namespaces: []
  maxCandidates: 10
  maxHops: 3
```

`enabled` 默认关闭。`namespaces` 为空时使用当前 Agent 的命名空间，Go
首版会拒绝其他命名空间。`maxCandidates` 范围为 `1..10`，`maxHops` 范围为
`1..5`。

## 静态优先与回退

应用已经选中静态目标时，用 `WithStaticTargetMatcher` 配合 `ToolFilter`
隐藏两个工具；同一运行中的工具直接调用和 `DiscoverSubAgents` 也会被拒绝。
目录不可用时，用 `WithStaticFallback` 返回配置的目标。权限拒绝、目录响应
异常、限流和调用方取消都不会触发回退。

默认调用器使用 `PolarisRequestTimeout` 限制目录查询、静态回退、实例解析与
A2A 调用的总耗时，并将单次 A2A 响应体限制为 4 MiB。自定义客户端选项不能
覆盖已校验的协议绑定和租户。默认调用器配合 `WithCatalogContext` 时必须提供
`naming.ContextInstanceLister`，否则按调用方隔离的凭证会失败关闭，不会
静默改用 SDKContext token 查询实例。

## 动态 SubAgent

需要 handoff 语义时，为请求创建专属协调者，并从同一候选池安装懒加载
SubAgent：

```go
result, err := discovery.DiscoverSubAgents(invocationContext, task, nil)
if err != nil {
	return err
}
coordinator.SetSubAgents(result.Agents)
```

不要把按调用方过滤的候选安装到并发请求共享的协调者上。

## 调用链

能够继续委派的接收端应安装可信调用链中间件：

```go
server, err := polarisa2a.NewA2AServer(runtime, agentRunner,
	polarisa2a.WithChainContext(polarisa2a.ChainMiddlewareOptions{
		Require: true,
		Verify: verifyAuthenticatedUpstream,
	}),
)
```

校验器必须先认证上游，再信任其调用链头。下游 Agent 只能保持或收紧传入的
跳数上限。

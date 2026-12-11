English | [Chinese](README.zh_CN.md)

# Dynamic A2A Agent discovery

This coordinator exposes `discover_agents` and `invoke_agent` to an LLM. It
queries the Polaris AI Agent catalog, keeps opaque candidate IDs for one root
run, revalidates the selected candidate, resolves one healthy instance, and
sends one blocking A2A 1.0 request.

The current catalog contract returns namespace, service name, type, and
metadata. Candidate descriptions, Skills, and `agentCardUrl` stay empty until
the publishing contract supplies them. The selected instance still provides
the validated AgentCard used for the A2A call.

## Build

The real Polaris catalog integration is behind the
`polaris_agent_discovery` build tag so this branch remains buildable with the
released `polaris-go v1.8.0` API. Use a `polaris-go` version that exposes
`NewAgentDiscoveryAPIByContext`.

```bash
go run -tags=polaris_agent_discovery ./examples/a2a-auto-discovery/coordinator \
  --server "$POLARIS_SERVER" \
  --namespace go-agent-naming-examples \
  --service trpc.polaris.examples.coordinator \
  --query "Find an Agent that can process a refund"
```

Start one or more registered A2A providers first, for example
`examples/a2a/provider`. The coordinator does not register a Polaris service
and needs no cleanup script.

## Configuration

```yaml
autoDiscovery:
  enabled: false
  namespaces: []
  maxCandidates: 10
  maxHops: 3
```

`enabled` defaults to `false`. An empty `namespaces` list uses the current
Agent namespace, and the first Go version rejects any other namespace.
`maxCandidates` is limited to `1..10`, while `maxHops` is limited to `1..5`.

## Static priority and fallback

Use `WithStaticTargetMatcher` with `ToolFilter` to hide both tools when the
application already selected a static target. The matcher also rejects direct
tool and `DiscoverSubAgents` calls for that run. Use `WithStaticFallback` to
return a configured Agent when the catalog is unavailable. Permission denial,
invalid catalog responses, rate limits, and caller cancellation do not fall
back.

The default invoker uses `PolarisRequestTimeout` for catalog queries, static
fallback, and the complete instance resolution and A2A call, and limits one
A2A response body to 4 MiB. Custom client options cannot override the
validated protocol binding or tenant.
`WithCatalogContext` requires a `naming.ContextInstanceLister` with the
default invoker; otherwise per-call credentials fail closed instead of
silently using the SDKContext token for instance discovery.

## Dynamic SubAgents

For handoff semantics, create a request-scoped coordinator and install lazy
SubAgents from the same candidate pool:

```go
result, err := discovery.DiscoverSubAgents(invocationContext, task, nil)
if err != nil {
	return err
}
coordinator.SetSubAgents(result.Agents)
```

Do not install caller-scoped candidates on a coordinator shared by concurrent
requests.

## Delegation chain

Receivers that can delegate again should install trusted chain middleware:

```go
server, err := polarisa2a.NewA2AServer(runtime, agentRunner,
	polarisa2a.WithChainContext(polarisa2a.ChainMiddlewareOptions{
		Require: true,
		Verify: verifyAuthenticatedUpstream,
	}),
)
```

The verifier must authenticate the upstream before its chain headers are
trusted. A downstream Agent can only keep or reduce the incoming hop limit.

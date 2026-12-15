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
`polaris_agent_discovery` build tag. For verification, `go.mod` pins
`github.com/peerless1024/polaris-go@v0.0.0-20261214093527-1144259f34aa`, the
current `peerless1024/feat/list-agents` revision that exposes
`NewAgentDiscoveryAPIByContext` and `model.WithAgentDiscoveryToken`. No local
`go.work` is required.

The adapter's `replace` directive is not inherited by downstream modules. A
consumer that enables `polaris_agent_discovery` must require a `polaris-go`
version containing polarismesh/polaris-go#301. Until that SDK is released, add
this override to the consumer's `go.mod`:

```go
replace github.com/polarismesh/polaris-go => github.com/peerless1024/polaris-go v0.0.0-20261214093527-1144259f34aa
```

`integration/downstream-consumer` verifies the consumer-side override in CI.

Run the two providers in separate terminals. Set `POLARIS_SERVER` to the
Polaris host and use a provider address reachable by the coordinator.

```bash
go run ./examples/a2a/provider --server "$POLARIS_SERVER" --port 18191 \
  --namespace go-agent-naming-examples --service billing-refund
go run ./examples/a2a/provider --server "$POLARIS_SERVER" --port 18192 \
  --namespace go-agent-naming-examples --service order-status
```

Search with one of the registered service names or a keyword such as `refund`.

```bash
go run -tags=polaris_agent_discovery ./examples/a2a-auto-discovery/coordinator \
  --server "$POLARIS_SERVER" \
  --namespace go-agent-naming-examples \
  --service trpc.polaris.examples.coordinator \
  --query "Use billing-refund to explain how to request a refund"
```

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
tool and discovered SubAgent calls for that run. If the catalog is unavailable,
`WithStaticFallback` can select an authorized static target for the root user
task. Discovery attempts the call at most once per run, charges one hop, and
returns the target's result in `fallback` without a new candidate ID. Permission
denial, invalid catalog responses, rate limits, and caller cancellation end the
search without a fallback.

The default invoker uses `PolarisRequestTimeout` for catalog queries, static
fallback, and the complete instance resolution and A2A call, and limits one
A2A response body to 4 MiB. The adapter applies the validated protocol binding,
tenant, and chain headers and rejects HTTP redirects.

Set a caller-specific token with `agent.WithCatalogToken(ctx, token)` on the run
context or in `WithCatalogContext`. Keep `x-polaris-token` out of outgoing gRPC
metadata at this entry point. For caller-specific credentials the default
invoker requires a `naming.ContextInstanceLister` that reads the effective
credential through `agent.CatalogTokenFromContext(ctx)`.

## Dynamic SubAgents

For handoff, create a coordinator per run. Its before-agent callback searches
and installs lazy SubAgents on the invocation used by `transfer_to_agent`.

```go
agentRunner := runner.NewRunnerWithAgentFactory("example", "coordinator",
	func(_ context.Context, _ frameworkagent.RunOptions) (frameworkagent.Agent, error) {
		callbacks := frameworkagent.NewCallbacks().RegisterBeforeAgent(
			discovery.SubAgentCallback("refund", nil),
		)
		return llmagent.New("coordinator",
			llmagent.WithModel(modelInstance),
			llmagent.WithAgentCallbacks(callbacks),
		), nil
	},
)
```

For the two-tool workflow, register `discovery.BeforeAgent` as the coordinator's
before-agent callback so parallel tool batches share the same run's candidates.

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
On such a run, known-service calls through `Runtime.NewRemoteAgent` also
consume a hop and propagate the chain.

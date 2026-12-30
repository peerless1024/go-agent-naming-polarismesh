# Polaris AI Registry integration for tRPC-Agent-Go

[English](README.md) | [简体中文](README.zh_CN.md)

`trpc-agent-naming-polarismesh` connects tRPC-Agent-Go to Polaris AI
Registry. It builds and freezes the A2A AgentCard, injects instance metadata
through `go-naming-polarismesh`, assembles Skill repositories, resolves healthy
A2A instances, creates A2A clients, and optionally registers and discovers MCP
servers and clients.

The module keeps the same ownership boundary as the broader AI Registry design:

- `polaris-go` owns Polaris protocols, AI Agent models, and Skill transport.
- `go-naming-polarismesh` owns instance registration, heartbeat, discovery, and
  governance.
- This module owns the tRPC-Agent-Go adapter and A2A assembly.

## Package layout

The implementation is organized by domain, following the layout used by
`trpc-agent-go`:

- `agent/`: Runtime, lifecycle, options, and provider integration.
- `agentapi/`: adapter-owned AI Agent service management API backed by Console.
- `agentcard/`: A2A AgentCard building, validation, and metadata encoding.
- `config/`: adapter configuration and Skill references.
- `naming/`: Polaris discovery, sticky selection, and A2A client resolution.
- `skill/`: Skill installation and executable repository assembly.
- `mcp/`: Optional MCP metadata, Service Contract, client pool, and watcher.
- `server/a2a/`: A2A server construction.
- `internal/`: errors, metrics, and test helpers.
- Root package: a thin compatibility facade over the domain packages.

The root package keeps compatibility entry points such as
`trpcagentpolaris.New(...)`; new code can import the domain packages directly.

## Requirements

- Go 1.21 or newer
- tRPC-Agent-Go v1.13.0 or newer
- tRPC-Go v1.1.0 or newer
- A2A 0.2.x and A2A v1 through `trpc-a2a-go` / `trpc-a2a-go/v2`
- `go-naming-polarismesh` with dynamic `MetadataProvider` support
- `trpc-mcp-go` v0.0.21-0.20261216110200-917cbba41c25 when using the optional `mcp/` package

## Provider quick start

Create one Runtime before the tRPC server starts, call `Prepare`, and let
`go-naming-polarismesh` register the instance. The adapter does not register the
instance itself.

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
config.Description = "Customer support agent"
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

// Start Serve only after Prepare succeeds.
```

`Prepare` builds an immutable AgentCard and registers this metadata provider
before `Serve`:

```text
ai-agent-name  = <service name>
ai-agent-card  = <complete A2A AgentCard JSON>
ai-a2a-version = 0.3 | 1.0
```

The adapter owns these three AgentCard keys. When `polaris-go` promotes
structured instance fields into `Instance.GetMetadata()`, validation and
parsing also accept `version`, `region`, `zone`, and `campus`. Those fields are
platform metadata rather than additional AgentCard contract keys; any other
unexpected key is rejected.

The instance host and version come from the AgentCard. Its port comes from
`RegistrationPort` (default `1`), and the instance protocol is the empty
string. One card produces one instance even when it advertises JSON-RPC,
HTTP+JSON, and gRPC interfaces. Every advertised interface must use the same
IP; business interface ports are never replaced by the registration port.

`Prepare` installs a complete host/port/version/protocol/metadata provider.
Go-naming reads it once for each registration; the application supplies only
generic lifecycle settings such as TTL. `RegistrationSnapshot()` is available
for inspection and explicit integration, with `SetProtocol=true` to clear the
instance protocol. No AgentCard parsing or AI policy remains in go-naming.
`UpdateAgentCard` and `UpdateAgentCardJSON` replace the full frozen snapshot;
a validation failure preserves the previous one.

Static instance metadata can be supplied explicitly with the canonical keys:

```go
runtime, err := polarisagent.New(
    polarisagent.WithService("Development", "customer-agent"),
    polarisagent.WithAgentInstanceMetadata("1.0", metadata),
)
```

Remove card metadata and `registration_port` from the naming YAML. Configure
the extension with `WithRegistrationPort` instead (default `1`, range
`1..65535`). Registration metadata must use the canonical three AgentCard keys
and `ai-a2a-version`; the card JSON bytes are preserved. Mixed sources and
conflicting framework configuration fail before registration. Naming remains
the sole registration/heartbeat owner.

If the provider is already installed by the current tRPC process, the Runtime
can reuse its SDK context explicitly:

```go
sdkContext, ok := polarisagent.SDKContextFromFramework("customer-agent")
if !ok {
	return errors.New("polaris registry context is not available")
}
```

## A2A server

`NewA2AServer` injects the frozen AgentCard. Start the server on the advertised
address, and call `Stop` after it has started. The example owns its TaskManager
and HTTP lifecycle when mounting `Handler` directly.

```go
import polarisa2a "trpc.group/trpc-go/trpc-agent-naming-polarismesh/server/a2a"

a2aServer, err := polarisa2a.NewA2AServer(runtime, agentRunner)
if err != nil {
	return err
}
// Start blocks until shutdown; an application shutdown handler calls
// a2aServer.Stop(shutdownCtx) after Start has begun.
if err := a2aServer.Start("127.0.0.1:18080"); err != nil {
	return err
}
```

The Runtime does not start a listener, manage a tRPC server, or close a borrowed
SDK context.

## Consumer quick start

The resolver filters out unhealthy and isolated instances, parses the instance
AgentCard with the `ai-a2a-version` schema, validates interface hosts against
the instance IP, and keeps a sticky instance for each caller key.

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
if err != nil {
	return err
}
_ = remoteAgent
```

The requested `protocolBinding` selects an interface from the card; the
instance port is not used to build the business request URL. The most recent
successfully resolved card is used only when Polaris discovery fails, and the
fallback is rebound to the requested interface. Invalid cards and host
mismatches are skipped before selection. Resolver fallback, sticky-caller, and
candidate state is isolated by protocol binding. The adapter does not silently
retry a streaming call after an event has been delivered. Invalid instances and
discovery fallback are reported through tRPC metrics and logs.

Custom A2A options are supplied by a `naming.RemoteAgentOptionsFactory`. Each
factory call owns a new client configuration; it can reuse a concurrency-safe
`http.RoundTripper`, but must create a new `http.Client` before applying options
such as `WithTimeout`. The factory may run concurrently for different remote
agents. Its context is only the construction budget, not the lifetime of later
requests. The adapter reuses the client while the card is unchanged. Card
updates do not wait for older event streams, which remain on their original
instance. Callers must consume each event channel or cancel its Run context.
Instance discovery and service-Skill reads use one bounded SDK attempt and
explicitly disable inherited retries. Synchronous SDK operations still cannot
be forcibly interrupted; cancellation is checked before and after each call.
If discovery changes during construction, the adapter discards the stale build
and retries at most three times. Factories must be safe to invoke again; empty
or permanently rejected snapshots fail without installing a stale client.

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

The example uses `net/http`, `time`,
`trpc.group/trpc-go/trpc-agent-go/agent/a2aagent/v1`, and
`trpc.group/trpc-go/trpc-a2a-go/v2/client`. Passing saved, mutable options directly
is replaced by this factory contract in the unreleased adapter API.

`NewRemoteAgent` and `NewRemoteAgentWithBinding` accept A2A 1.0 option factories
only. If a selected interface uses A2A 0.2.x while non-nil v1 factories are
provided, construction fails with `ErrProtocolOptionsMismatch` instead of
silently ignoring the options. To configure A2A 0.2.x clients, use
`NewRemoteAgentWithBindingAndProtocolOptions` with
`RemoteAgentProtocolOptions{V0: ...}` and `RemoteAgentV0OptionsFactory`; only
the factory list matching the selected wire protocol version is invoked.

## Dynamic Agent discovery

`Runtime.NewAutoDiscovery` creates the `discover_agents` and `invoke_agent`
tools. Discovery is disabled by default, so the returned tool list is empty
until `autoDiscovery.enabled` is set.

```yaml
autoDiscovery:
  enabled: false
  namespaces: []  # empty uses the current Agent namespace
  maxCandidates: 10
  maxHops: 3
```

The first Go version accepts only an empty namespace list or the current
namespace. `maxCandidates` is limited to `1..10`, and `maxHops` to `1..5`.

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

Candidate IDs are opaque and scoped to one root run. A newer search invalidates
the previous IDs, including an in-flight invocation that has not started its
remote call. Invocation revalidates the selected catalog entry, queries only
that service, verifies the instance's original namespace and service, rejects an AgentCard with another name, excludes
push-empty-protected instances, and sends one blocking A2A 1.0 request.
`BeforeAgent` initializes the candidate pool before Runner creates tool views.
For handoff, use `DiscoverSubAgents` inside that callback on a request-scoped
coordinator. The example below links to the full handoff setup.

`WithStaticTargetMatcher` hides both tools and also rejects direct tool or
`DiscoverSubAgents` calls for the same statically matched run. The default
invoker bounds catalog queries, static fallback, and the complete
instance-resolution and A2A call with `PolarisRequestTimeout`, caps one A2A
response body at 4 MiB, and applies the validated protocol binding and tenant
after custom client options.

The current server catalog returns namespace, name, type, and metadata.
Candidate descriptions, Skills, and `agentCardUrl` remain empty until the
publishing contract supplies them. The selected instance provides the
validated AgentCard used for the call.

The real Polaris catalog adapter is behind the `polaris_agent_discovery` build
tag. This branch requires the official Polaris SDK revision with Agent discovery
(polarismesh/polaris-go#301), call monitoring (polarismesh/polaris-go#302), Agent
catalog cache refresh (polarismesh/polaris-go#305), and the v2 Push
batch-semantics change (polarismesh/polaris-go#306, merged to main). It also
pins the A2A client revision that provides the call completion callback. The
root module depends on the official main-branch revision directly without a
`replace`. Consumers using v2 Push (`type: push` with `reportVersion: 2`) need
an official version containing #306 or newer.

```go
require github.com/polarismesh/polaris-go v1.8.1-0.20261225024342-65bb1dc0bee5
require trpc.group/trpc-go/trpc-a2a-go v0.2.6-0.20261222072737-6fc6f4694d08
require trpc.group/trpc-go/trpc-a2a-go/v2 v2.0.0-alpha.3.0.20261222072755-7b424481427c
```

`integration/downstream-consumer` is a separate module that also depends
directly on the same official revision without a `replace`. CI builds it with
and without the `polaris_agent_discovery` tag.
The built-in polaris-go Agent catalog authenticates with the SDKContext
`global.serverConnector.token` and uses the SDK local catalog cache
(polarismesh/polaris-go#305). `WithCatalogToken` on the run context and
`WithCatalogContext` remain available for custom catalogs and instance listers;
a catalog token passed to the built-in SDK catalog must be omitted or match the
SDKContext token, otherwise it returns `ErrCodeAPIInvalidArgument`. The current
`ConsumerAPI.GetInstances` API has no context, so per-caller instance
credentials require a `naming.ContextInstanceLister`; the default lister uses
the SDKContext token. A context-aware lister reads the effective token with
`CatalogTokenFromContext`. A server
that ignores `SERVICE_TYPE_AI_AGENT` is reported as unsupported instead of
returning ordinary microservices as Agent candidates.

Receivers that can delegate again should install `server/a2a.WithChainContext`
with an upstream verifier. See the
[dynamic discovery example](examples/a2a-auto-discovery/README.md).

## Skills

Skill loading supports three modes:

| Mode | Behavior |
| --- | --- |
| `names` | Install only explicit `SkillRefs`; skip List. |
| `published` | Page through published Skills, bounded by list/max limits, and install each active version. |
| `mounted` | Read `extended_metadata` from an AI Agent service and install its `namespace:name` references. |

`SkillRefs` take precedence over service-level references. References are
deduplicated by `namespace:name@version` and sorted before installation.

```go
config.SkillCacheDir = "./var/polaris-skills"
config.SkillMode = polarisconfig.SkillModeMounted
config.SkillRefs = []polarisconfig.SkillRef{
	{Namespace: "Production", Name: "weather", Version: "1.0.0"},
}
config.UseServiceSkills = true
config.MountSkills = true
```

The Runtime installs every selected Skill through the Polaris `SkillAPI`,
verifies that each result stays inside the cache root and contains `SKILL.md`,
then creates a `skill.Repository`.
Published Skill list and install calls honor the remaining load or refresh
deadline; an SDK context created by the Runtime also aligns Skill message and
download timeouts with `PolarisRequestTimeout`.

Published and mounted repositories can refresh atomically through
`SkillListRefresh`. A failed refresh keeps the previous complete repository.
`SkillFailureThreshold`, `SkillListLimit`, `SkillMaxSkills`, and
`SkillCacheMaxAge` bound failures, pagination, capacity, and stale cache repair.

See [`examples/skill`](examples/skill) for two runnable flows: `agent` installs
one explicit `names` reference and loads it with an LLM `skill_load`, while
`dynamic-agent` starts with `mounted` mode and no Skills, then hot-reloads
Skills mounted on its registered `AI_AGENT` service through Console or
`AgentAPI` without restarting.

`MountSkillsReplace` defaults to true in `DefaultConfig`: replacement mounts and
installs only the explicit set, including an empty set to clear old references.
Merge mounts submit only the configured ID, name, and version. An explicit
reference to an existing ID replaces its summary with those fields, matching
the Polaris Writer contract; unmentioned IDs retain their latest Console data.
With `UseServiceSkills` and merge enabled, installation uses the service returned
by the mount operation. Each package must expose exactly its selected `SKILL.md`,
whose repository name matches the reference. Mounting is a service mutation and
is not rolled back if a later installation fails.

## MCP

The optional `mcp/` package adapts `trpc-mcp-go` without moving MCP framework
types into the root package or `polaris-go`.

- `PrepareServer` builds and validates `mcp-server-name`,
  `mcp-protocol-version`, and the transport-specific endpoint path.
- `PreparedServer.WrapRegistry` connects to the local MCP route after instance
  registration, then reports the startup catalog of Tools, Resources, and
  Prompts to Polaris. Use `PrepareRegistryConfig` for one static endpoint,
  enable `provider.reportServiceContractEnable` before creating the SDK context,
  and start the MCP listener before calling `Register`. Pass a fresh,
  endpoint-specific registry to `WrapRegistry`. It wraps `base.Provider` to
  validate the final registration request after dynamic metadata is applied.
  Use the returned registry for registration and deregistration. An empty
  catalog leaves the stored contract intact.
- The default `fail-fast` policy attempts to deregister the instance and
  returns the error when collection or reporting fails. The example uses
  `warn`, which logs the failure and keeps the instance available. One instance
  per service and contract version can report the shared catalog.
- `CollectContract` also reads the declared capabilities for manual reporting.
  The contract type is `mcp`, with feature types `101/102/103` for Tools,
  Resources, and Prompts. Report through `ProviderAPI.ReportServiceContract`
  and query through `ConsumerAPI.GetServiceContract`.
- `NewClient` supports SSE and Streamable HTTP; `NewStdioClient` keeps stdio
  local and never creates a network instance.
- `Pool` and `Watcher` maintain one initialized client per healthy instance,
  detect endpoint/path/protocol replacements, and report call results as
  `InstanceTypeMCP`.

Automatic reporting uses the upstream `trpc-mcp-go` version pinned in `go.mod`
for raw Tool declarations and session cleanup. The collector preserves nested
Tool schemas and validates the object-typed root required by MCP. When
Resources share a display name, Polaris stores distinct names derived from
their URIs. The original name and URI remain in each Resource's JSON.

Streamable HTTP session termination after failed initialization is best
effort. It may finish after `NewClient` returns when the initialization
deadline expires.

Adapter clients retain initialization capabilities. External connectors must
implement `ServerCapabilitiesProvider` or supply the actual initialization
capabilities through `Config.ServerCapabilities` before collecting a contract.
Errors from declared capabilities remain failures.

Client operations are serialized per connector; queueing is cancellable and
included in `Timeout`. The adapter disables the independent Streamable HTTP
GET SSE connection. POST SSE responses and legacy SSE remain supported.
Custom Streamable HTTP pool factories
must return an adapter `NewClient` or another concurrency-safe connector, not a
bare `trpc-mcp-go.Client`.
Custom connectors must honor request contexts and synchronize background work.
Synchronous notification callbacks must enqueue requests to the same connector
instead of waiting for them inside the active request.

Polaris currently stores `service_contract_detail.method` as `VARCHAR(32)`.
MCP notification names longer than that are retained in the contract JSON
`notifications` field instead of being truncated or sent as an invalid
InterfaceDescriptor. Core request methods remain stored as server interfaces.

## Call monitoring

- **Agent to Agent.** A resolver backed by `ConsumerAPI` reports each A2A
  `SendMessage` and `SendStreamingMessage` completion for the selected Polaris
  instance. A custom lister can implement `UpdateServiceCallResult` or be paired
  with `ResolverOptions.Reporter`. The resolver owns the A2A completion callback
  when reporting is enabled. Waiting, submitted, and canceled calls are reported
  as `unknown`.
- **Agent to MCP.** Set `PoolConfig.Reporter` to your `ConsumerAPI`. The pool
  reports once per `CallTool` after instance selection. `PoolConfig.OnCallCompletion`
  also exposes the tool name, registered endpoint path, completion time, and the
  last tool POST attempt's HTTP status. The adapter uses the MCP method from
  the request context, so status capture works for large bodies, includes task
  submissions (`WithTasks`), and excludes `tasks/get` polling and redirected GETs.
  Task submissions remain non-replayable. The status is `0` if the attempt
  receives no response or a custom handler or connector bypasses the HTTP
  observer. Empty, control-character, invalid UTF-8, and overlong Tool names map
  to `__invalid__`. New names beyond 1024 distinct values per pool map to
  `__overflow__`. Valid names matching either reserved label after stripping any
  leading backslashes get one extra backslash in the metric label.
  `ToolCallCompletion.ToolName` keeps the raw name.

Each resolver and pool submits completed calls to its Reporter from one
background worker. The queue holds up to 256 pending reports and drops new
reports when full. Reporter errors and drops produce rate-limited warnings.
`PoolConfig.OnCallCompletion` still runs inline. Close the resolver and pool
before destroying the SDK context. Each `Close` gives accepted reports up to one
second to drain. Unsent reports are discarded when the deadline expires. An
already running Reporter call can finish after `Close`. A2A calls that finish
after the resolver stops accepting reports still deliver their business results.

Enable `global.statReporter` in the Polaris SDK configuration for metric export.
Set the Prometheus `reportVersion` to `2`. The SDK exports seven service-call
metrics: total, success, 4xx, 5xx, total duration, maximum duration, and minimum
duration. Durations use decimal milliseconds. MCP keeps
`callee_method=tools/call` and adds `callee_tool`; Agent samples use
`callee_instance_type=agent` with an empty Tool label.

See [`examples/monitoring`](examples/monitoring/README.md) for a runnable
sample: question mode configures an LLM API key, asks an Agent questions that
drive MCP tool calls, and reports both call types with Pull by default or Push
when selected.

In `push` mode, MCP and Agent use separate
`/metrics/job/polaris-client/callee_instance_type/{mcp,agent}` paths. Each fixed
batch carries the v2 version, SDK context ID, batch ID, and UTC completion minute
headers. The SDK treats HTTP 200 or 202 as acceptance. Durable persistence,
cross-replica deduplication, and Barad aggregation remain gateway-side
responsibilities. Ordinary microservice, rate-limit, and circuit-breaker
metrics keep the v1 instance path.

## Polaris APIs

The Runtime creates this adapter's local `AgentAPI` and the `polaris-go` `SkillAPI`
from the same borrowed SDK context used by `go-naming-polarismesh`. Default Agent
service reads use ConsumerAPI, including mounted Skill metadata, without Console.
Service Contracts are reported through ProviderAPI and queried through ConsumerAPI.
Core has no `ServiceAdminAPI`, `AgentAPI`, or `MCPAPI`.

`WithAgentAPI` and `WithSkillAPI` are available for custom implementations and
isolated tests. Production callers normally only provide `WithSDKContext`.

Optional service writes require an explicitly configured adapter API:

```go
agentAPI := agentapi.NewByContext(sdkCtx,
    agentapi.WithConsole([]string{"http://127.0.0.1:8090"}, consoleToken, 5*time.Second),
)
defer agentAPI.Destroy()
```

Pass it through `agent.WithAgentAPI` when `EnsureService` is enabled. Without
Console, writes return `ErrCodeServiceWriteUnsupported`; instance registration
through go-naming remains available. Console request models, configuration, and
transport are adapter-owned. Destroy releases only adapter-owned resources, not
the borrowed SDK context. Final-Skill clearing still requires Polaris `v2.2.0.0`
or newer for explicit empty extended metadata support.

## Lifecycle

The supported order is:

```text
New -> Prepare -> Serve -> stop serving -> Runtime.Close
```

- `Prepare` is idempotent.
- `Close` is idempotent.
- Methods reject use before `Prepare` or after `Close`.
- A context passed with `WithSDKContext` is borrowed and never destroyed.
- The instance remains owned by tRPC and `go-naming-polarismesh`; `Close` does
  not deregister it.

## Development

The A2A completion observers, MCP request method context, and the polaris-go v2
Push compatibility fix (polarismesh/polaris-go#306, merged to main) are all
available from the official upstream revision in `require`. Neither the root
module nor `integration/downstream-consumer` uses a `replace`. After changing
dependencies, run `go mod tidy` in both modules and verify with
`go mod tidy -diff`. Run v2 Push builds with the matching gateway.

The generic naming adapter is pinned to `trpc-naming-polarismesh v1.1.0`. There
are no filesystem replacements.

```bash
go test -race -count=1 ./...
go vet ./...
golangci-lint run ./...
```

## Runnable Examples

The examples follow the runnable style of `trpc-agent-go`: a real Agent Runner
and a real Polaris AI Registry, with either an LLM Agent or a deterministic
Agent per role.

| Example | What it demonstrates | LLM key |
| --- | --- | --- |
| [examples/a2a](examples/a2a) | AgentCard registration, Polaris discovery, A2A unary/streaming | Yes |
| [examples/mcp](examples/mcp) | MCP metadata, Service Contract, discovery, and tool calls | Yes |
| [examples/skill](examples/skill) | Publish a Skill; `agent` loads it with an LLM `skill_load`, while `dynamic-agent` needs no LLM and hot-reloads Skills mounted after registration | `agent`: yes; `dynamic-agent`: no |
| [examples/a2a-agentcard](examples/a2a-agentcard) | Registered Agent A calls two versioned Agent B instances | No |
| [examples/a2a-auto-discovery](examples/a2a-auto-discovery) | An LLM coordinator searches the Agent catalog and invokes a selected A2A Agent | Yes |
| [examples/monitoring](examples/monitoring) | A2A and MCP call metrics from deterministic replay or an LLM Agent answering questions with MCP tools; Pull by default, Push optional | Optional |

The `a2a`, `mcp`, `skill/agent`, and `a2a-auto-discovery` examples, and the
monitoring question mode, require an OpenAI-compatible model endpoint.
`skill/dynamic-agent` and deterministic monitoring replay need no LLM key.
Every example requires a Polaris host at runtime.
Provider examples and `examples/monitoring` have a `cleanup.sh` with `--dry-run`,
`--force`, and `--delete-service` support. The Skill cleanup script removes both
Skill Agent services and the published Skill. The monitoring question mode
registers an `AI_AGENT` service; deterministic replay registers no resources.
The `a2a-agentcard` provider defaults to the Polaris AI Registry AgentCard
1.0/0.3 multi-protocol enhancement; explicit `-role agent-a|agent-b` selects
the multi-version flow.

## Full Integration Tests

The [monitoring suite](integration/monitoring/test.md) runs on loopback:
Pull checks the metrics, and Push checks that the receiver accepts the request.

`integration/` contains focused real-service suites for A2A, A2A 0.2.x, dynamic
Agent discovery, MCP, Skill (published install and mounted dynamic refresh),
and the registered `a2a-agentcard` flow. They use deterministic or scripted
models, so no LLM API key is required. The Polaris host must be supplied
through `POLARIS_SERVER`; Discovery, Console, and Skill ports default to 8091,
8090, and 8094. Tests use a dedicated `go-agent-naming-e2e` namespace and
unique per-run resources.

```bash
export POLARIS_SERVER=your-polaris-host
bash integration/cloud/run-e2e.sh
```

`run-e2e.sh` runs the suites and then real monitoring verification: Push
against `http://$POLARIS_SERVER:9091` by default, with
`--monitoring-mode=pull` for Pull content checks or `--monitoring-mode=none` to
skip monitoring. Use `--pushgateway-address` when the gateway is elsewhere.

Each test creates uniquely named services and cleans up only its own services
in `t.Cleanup`; all Skill cases reuse one shared Skill fixture prepared by
`integration/cloud/fixtures.sh` instead of publishing a Skill per case. The
shared namespace is retained. See the [integration guide](integration/README.md)
for suite details and environment variables, and
[`integration/cloud/`](integration/cloud/README.md) for cloud deployment.

For a killed run, [`integration/cloud/cleanup.sh`](integration/cloud/cleanup.sh) removes
resources by run ID.

The same integration tree can be packaged for a cloud test workflow with
`integration/cloud/build-package.sh`; all cloud scripts, fixtures, packaging and
cleanup materials live under `integration/cloud/`. Upload, execution, and cleanup
remain owned by the cloud environment. `make -C integration package TARGET=linux/amd64`
builds every test and example binary before creating the package, so the cloud
machine does not need Go. Tokens are never copied into the package.

## License

Copyright (C) 2026 Tencent. All rights reserved.

Licensed under the [Apache License, Version 2.0](LICENSE).

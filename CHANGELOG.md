# Changelog

[English](CHANGELOG.md) | [简体中文](CHANGELOG.zh_CN.md)

All notable changes to this project will be documented in this file.

## v0.1.0 - Unreleased

- Add Runtime configuration, optional SDK context ownership, and lifecycle
  management.
- Build and validate A2A 0.3/1.0 AgentCards, complete multi-interface cards,
  raw JSON/signature preservation, and the three AgentCard metadata keys.
- Accept platform fields promoted into SDK instance metadata (`version`,
  `region`, `zone`, and `campus`) while rejecting unexpected metadata keys.
- Integrate dynamic metadata providers with `go-naming-polarismesh`.
- Add atomic metadata/host/version/registration-port/protocol/TTL snapshots and
  registration port `1` defaults with empty instance protocol.
- Own all AgentCard/A2A/MCP preparation and static configuration conflicts in
  the extension; go-naming consumes only generic frozen fields.
- Add explicit `WithAgentInstanceMetadata` support for canonical three-key
  static metadata.
- Rewrite the runnable examples around official-style LLM Agents for A2A, MCP
  Service Contract and tool discovery, and Skill publish/install/load flows.
- Replace the monolithic E2E runner with focused A2A, MCP, Skill, and A2A
  AgentCard real-service integration suites using deterministic or scripted
  models and owned-resource cleanup.
- Pin fetchable `polaris-go` and `go-naming-polarismesh` main snapshots, upgrade
  tRPC-Go to v1.1.0, and remove filesystem replacements.
- Add the adapter-owned `AgentAPI` using ConsumerAPI for default service reads
  and integrate SkillAPI through the borrowed SDK context. Migrate Console
  management, request models, configuration, and regression tests into adapter
  internals after removing Core ServiceAdminAPI and AgentAPI, with no Core shim.
- Require explicit `agentapi.WithConsole` for optional service management.
  Preserve tri-state updates, revision/owner/Force guards, unknown metadata,
  uncertain-write recovery, and the final-Skill empty-list server limitation.
- Keep missing resource revisions empty and preserve borrowed SDKContext ownership.
- Add `names`, `published`, and `mounted` Skill modes, paginated published
  loading, service `namespace:name` parsing, failure thresholds, bounded
  capacity, stale-cache repair, and atomic periodic repository refresh.
- Add healthy-instance discovery, AgentCard schema/host validation, interface
  selection by `protocolBinding`, sticky selection, bad-card skipping, metrics,
  and cached-card fallback rebound to the requested interface.
- Restrict the fixed tRPC-Agent A2A client to JSONRPC and HTTP+JSON, reject
  unsupported bindings before discovery, and skip incompatible wire versions
  while allowing a 0.3 card to advertise a consumable 1.0 additional interface.
- Route A2A client calls to the selected interface URL and serve JSON-RPC from
  its advertised interface path, including multi-interface cards.
- Add optional MCP server metadata, Contract collection/reporting, SSE,
  Streamable HTTP, stdio, client pool/watch replacement detection, and
  `InstanceTypeMCP` call reporting. Contract reporting uses
  `ProviderAPI.ReportServiceContract`; queries use `ConsumerAPI.GetServiceContract`.
- Bound MCP initialization and tool calls, protect in-flight connectors during
  pool refresh/close, and report MCP result-level errors as failures.
- Serialize MCP connector requests with bounded, cancellable admission, retain
  initialization capabilities, and collect/project only declared contract
  capabilities. Disable unsafe independent Streamable HTTP GET SSE while keeping
  POST SSE and legacy SSE. Use the pinned `trpc-mcp-go`
  v0.0.21-0.20261216110200-917cbba41c25 revision for raw Tool declarations,
  session cleanup, and safe stdio process shutdown.
- Preserve complete discovered AgentCards and default streaming behavior, reject
  malformed interface versions without panic, advance Skill pagination by raw
  windows, and start/drain Skill refreshes within Runtime lifecycle ownership.
- Isolate Resolver fallback, sticky-caller, and candidate state by protocol
  binding so one binding's failure cannot evict another binding's cache.
- Bound published Skill list and install operations by the remaining load
  deadline, and align owned SDK Skill message/download timeouts with the
  configured Polaris request timeout.
- Preserve legacy mounted-plus-explicit Skill merging and make empty or
  overlapping Skill refreshes converge deterministically.
- Preserve MCP notification names longer than the Polaris 32-character
  InterfaceDescriptor method limit in contract JSON instead of truncating
  them.
- Add A2A client and server helpers.
- Add an `a2a-agentcard` demo where a registered Agent A calls two versioned
  registered Agent B instances with bilingual guides and guarded cleanup.
- Add build-tag-isolated integration suites for A2A, MCP, Skill, and registered
  Agent A/B flows, with a shared real-Polaris harness and per-test
  owned-resource cleanup.
- Reorganize user-facing programs under `examples/` and complete real-service
  verification under `integration/`, with bilingual guides for each directory.
- Add per-example and run-ID cleanup scripts with dry-run, instance identity,
  Service Contract, and Skill owner checks.
- Make the a2a-agentcard provider default to the Polaris AI Registry AgentCard
  1.0/0.3 multi-protocol enhancement and no-serve registration; explicit
  `-role` retains the multi-version Agent A/B flow.
- Add `integration/verify_all.sh` for running the real suites with explicit
  server, namespace, run ID, and per-operation timeout settings.
- Cover the nested Agent A to registered Agent B invocation path in both the
  runnable example and the dedicated real a2a-agentcard integration suite.
- Document that clearing service Skill references with explicit empty
  `extended_metadata` requires Polaris `v2.2.0.0` or newer.
- Add tests, race validation, README documentation, and CI.
- Require Go 1.21.
- Add default-off dynamic Agent discovery with `discover_agents` and
  `invoke_agent`, run-scoped candidate IDs, catalog revalidation, selected-only
  instance resolution, static fallback, lazy SubAgents, trusted hop-chain
  middleware, and a build-tagged Polaris catalog adapter.
- Report A2A Agent and MCP `tools/call` completions through the Polaris
  `ConsumerAPI` with the seven v2 service-call metrics, bounded background
  reporting queues, rate-limited warnings, and a one-second drain on `Close`.
- Capture the actual MCP `tools/call` POST status, including large bodies and
  task submissions, while excluding `tasks/get` polling and redirected GETs;
  normalize invalid, overflow, and reserved Tool labels while keeping the raw
  name in `ToolCallCompletion`.
- Support A2A 0.2.x clients with v0 option factories, preserved v0 endpoint
  paths and AgentCard identity, v1-only auto-discovery selection, and non-2xx
  HTTP status propagation to completion reporting. Depend on the official
  `trpc-a2a-go` v0.2.x and v2 modules without `replace` directives.
- Add runnable Pull/Push call monitoring examples with deterministic replay and
  LLM question mode, loopback `/chat`, `/trigger`, and `/healthz` endpoints,
  loopback regression tests, real-Polaris Pull and cloud Push runners, a mixed
  failure and latency scenario, and A2A v0.2.x integration coverage.
- Adapt AI Agent service writes to Polaris server-injected `disable-discover`
  metadata: creation omits the key and accepts the server value, while updates
  preserve the existing value unless explicitly set.
- Remove the temporary Push gateway batch-semantics option, accept bare HTTP 200
  or 202 responses for v2 Push, pin the official `polaris-go` revision with
  #305 and #306, and authenticate the built-in Agent catalog with the SDKContext
  `global.serverConnector.token`.
- Run real monitoring verification from `integration/verify_all.sh`, defaulting
  to Push with Pull and none modes, and document the cloud test flow in
  `integration/test.md`.
- Append a build timestamp to integration package archives so repeated builds
  do not overwrite earlier packages.
- Add a deterministic no-LLM `examples/skill/dynamic-agent` that starts without
  mounted Skills and hot-reloads Skills mounted after registration, plus the
  real-Polaris `TestMountedSkillRefreshAfterRegistration` case and
  `skill-mounted` retained-suite wiring.
- Surface Console business errors from the Skill publisher, extend cleanup
  scripts for the dynamic Agent, and update bilingual example and integration
  documentation for dynamic mounting.

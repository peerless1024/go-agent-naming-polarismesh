English | [Chinese](test.zh_CN.md)

# A2A Registration, Discovery, Streaming and Cancellation

## Test Function

`TestA2ARegistrationDiscoveryStreamingAndCancellation` in
[e2e_test.go](e2e_test.go).

## Processes

| Process | Count | Purpose |
| --- | --- | --- |
| Prebuilt test binary | 1 | Creates the Polaris Context, starts the in-process A2A HTTP listener, registers the provider instance, runs the consumer, and performs assertions |
| A2A server | In-process | Uses the real HTTP handler and a loopback listener; no separate provider subprocess |
| Polaris | External | Supplied by `POLARIS_SERVER`; the test does not start a Polaris server |

There is no standalone Provider or Client process. The test intentionally runs
the provider server in the test process so the full A2A wire path can be
verified without shell orchestration.

## Services

| Resource | Value |
| --- | --- |
| Namespace | `go-agent-naming-e2e` by default |
| Service | `gan-e2e-<run-id>-a2a` |
| Type | `AI_AGENT` |
| Instances | 1 healthy instance |
| Instance host | Local IP that reaches Polaris |
| Registration port | `1` |
| Instance version | `v1.0.0` |
| Instance protocol | Empty |
| Metadata | `ai-agent-name`, `ai-agent-card`, `ai-a2a-version=1.0` |
| Business A2A port | Random free port |
| A2A path | `/a2a` |

The service is created through the Console service writer before registration
and removed after the case.

## Call Relationship

```text
test consumer Runtime
        │
        ├─► Polaris Discover ─► AI_AGENT instance
        │
        └─► AgentCard JSONRPC endpoint ─► in-process A2A server
                                             │
                                             └─► EchoAgent
                                                   │
        ◄──────────── A2A events ──────────────────┘
```

The consumer selects the JSONRPC interface from the discovered AgentCard; it
does not construct the business URL from `instance.host:instance.port`.

## Cases

### [case 1.1 registration and discovery]

Operation: create the AI_AGENT service, prepare the Runtime, register the
instance through `go-naming-polarismesh`, and wait for a healthy instance.

Expected: exactly one healthy instance has the three AgentCard metadata keys,
version `v1.0.0`, registration port `1`, and empty protocol.

### [case 1.2 unary invocation]

Operation: resolve the remote Agent through Polaris with binding `JSONRPC` and
send `hello`.

Expected: the response is `echo|v1.0.0|hello`.

### [case 1.3 streaming invocation]

Operation: send `stream` through the streaming A2A path.

Expected: the event stream contains at least four real events and the final
text contains the stream response.

### [case 1.4 cancellation]

Operation: start the continuous `hold` stream, consume one event, and cancel
the run context.

Expected: the provider observes cancellation (`Canceled > 0`) and returns to
zero active invocations within the bounded wait.

## Dynamic Discovery Test

`TestA2AAutoDiscoverySearchInvalidationAndInvocation` in
[auto_discovery_e2e_test.go](auto_discovery_e2e_test.go) registers two
AI_AGENT providers in the same run and drives the adapter tools directly.

| Resource | Value |
| --- | --- |
| Provider services | `gan-e2e-<run-id>-auto-billing`, `gan-e2e-<run-id>-auto-order` |
| Coordinator service | `gan-e2e-<run-id>-auto-coordinator`, not registered |
| Instances | One healthy instance per provider |
| Catalog | Real Polaris `SERVICES + SERVICE_TYPE_AI_AGENT` query |
| A2A call | One blocking JSON-RPC request to the selected provider |

The default `integration` build uses a test-local raw gRPC catalog. Building
with `integration,polaris_agent_discovery` uses the adapter's real
`polaris-go` catalog API from the official revision pinned in `go.mod`. The target
server must honor `SERVICES + SERVICE_TYPE_AI_AGENT`; an older server that
returns microservice entries is classified as unsupported and the case fails
without falling back.

Use `integration/cloud/verify-auto-discovery.sh` to build and run only this case
with the real SDK catalog. The script also works from the cloud package and
does not require Go when `a2a-auto-discovery.test` is present.

`integration/cloud/run-e2e.sh` also runs this case from
`a2a-auto-discovery.test`. It skips the same case in `a2a.test`, so aggregate
real-service verification exercises the SDK-backed catalog without running the
raw gRPC catalog variant twice.

The runner starts the test process in
`integration/cloud/.logs/<run-id>-auto-discovery-run/`. Its stdout/stderr is written
below `log/` together with the Polaris SDK logs, while persisted LocalCache
data is written below `polaris/`. The aggregate runner log remains
`integration/cloud/.logs/<run-id>-auto-discovery.log`.

### [case 2.1 search and invocation]

Operation: search the exact billing service name, then invoke its opaque
candidate ID with `hello`.

Expected: the billing candidate is returned and the blocking A2A result is
`echo|v1.0.0|hello`.

### [case 2.2 candidate invalidation]

Operation: search the order service in the same root invocation, then invoke
the previous billing candidate ID.

Expected: the old ID returns `candidate_expired` and the order candidate is
current.

### [case 2.3 hop limit and lazy SubAgent]

Operation: invoke at hop 3 with max 3, then discover lazy SubAgents in a new
root invocation and run the selected order Agent.

Expected: the hop-limited call returns `hop_limit_exceeded`; the lazy SubAgent
revalidates and returns `echo|v1.0.0|hello`. The lazy run retries while the
second provider's instance reaches the consumer cache.

## Dynamic Skill Mount

`TestDynamicSkillMountAfterRegistration` in
[dynamic_skill_e2e_test.go](dynamic_skill_e2e_test.go) is the real
`a2a/dynamic_skill` case:

1. Create AI_AGENT service
   `gan-e2e-<run-id>-a2a-dynamic-skill-agent` and reuse the shared Skill
   prepared by `integration/cloud/fixtures.sh` or supplied externally.
2. Start the Runtime in `SkillModeMounted` with no mount; `/skill-list` returns
   `No skills`.
3. After registration, mount the Skill through Console
   `AgentAPI.MountSkills`; ownership lives in cloud `fixtures.json`, and the
   test never creates or deletes a Skill.
4. Without restarting the Runtime, periodic refresh makes `/skill-list` and
   `/skill <name>` return the name and published body while instance ID, host,
   registration port, and business port remain unchanged.

This covers the same real mount semantics as LangGraph/AgentScope
`a2a/dynamic_skill`.

## Verification

The test asserts:

- `ai-agent-name`, `ai-agent-card`, and `ai-a2a-version=1.0`.
- Instance version `v1.0.0`, registration port `1`, and empty protocol.
- AgentCard discovery through Polaris.
- Exact unary response.
- Streaming output and event count.
- Provider cancellation and active-invocation cleanup.
- Dynamic catalog search, opaque candidate invalidation, selected-only A2A
  invocation, hop-limit rejection, and lazy SubAgent execution.

## Cleanup

The provider is deregistered and the AI_AGENT service is deleted in
`t.Cleanup`. The shared Skill fixture is cleaned by cloud `run-e2e.sh` or
`cleanup.sh --delete-services`; the shared namespace is retained. With
`--retain`, processes, services, and the shared Skill remain until explicit
cleanup.

## Run

```bash
make -C integration build
POLARIS_SERVER=your-polaris-host \
  POLARIS_SKILL_NAME=<shared-skill-name> \
  POLARIS_SKILL_VERSION=<active-version> \
  "integration/bin/$(go env GOOS)-$(go env GOARCH)/a2a.test" \
  -test.count=1 -test.v -test.timeout=10m

# Real polaris-go AgentDiscoveryAPI:
bash integration/cloud/verify-auto-discovery.sh \
  --server=your-polaris-host
```

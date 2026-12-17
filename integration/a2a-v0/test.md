English | [Chinese](test.zh_CN.md)

# A2A v0.2.x Registration, Discovery, Calls and Pull Monitoring

## Test Function

`TestA2AV02RegistrationDiscoveryCallAndPullMonitoring` in
[e2e_test.go](e2e_test.go).

## Processes

| Process | Count | Purpose |
| --- | --- | --- |
| Prebuilt test binary | 1 | Creates the Polaris context, starts the in-process v0.2.5 JSON-RPC server, registers the provider, resolves it through the v0 client, and verifies Pull metrics |
| A2A v0.2.5 server | In-process | Serves the AgentCard and `message/send` / `message/stream` JSON-RPC methods on a loopback listener |
| Polaris | External | Supplied by `POLARIS_SERVER`; the test does not start a Polaris server |

There is no separate Provider or Client process. The full registration,
discovery, v0 wire path, completion observer, and Pull exporter run in one test
process.

## Services

| Resource | Value |
| --- | --- |
| Namespace | `go-agent-naming-e2e` by default |
| Service | `gan-e2e-<run-id>-a2a-v0` |
| Type | `AI_AGENT` |
| Instances | 1 healthy instance |
| Instance host | Local IP that reaches Polaris |
| Registration port | `1` |
| Instance version | `v1.0.0` |
| AgentCard schema | `0.3` |
| Interface protocol | `0.2.5` JSON-RPC |
| Business A2A path | `/a2a` |

The instance metadata keeps the AgentCard schema version `0.3` while its
interface declares A2A protocol `0.2.5`. The resolver must select the v0
client from that interface version.

## Call Relationship

```text
v0 resolver
    │
    ├─► Polaris Discover ─► AI_AGENT instance
    │
    └─► AgentCard JSONRPC endpoint ─► in-process v0.2.5 server
                                         │
                                         ├─► message/send
                                         └─► message/stream
```

## Cases

### [case 1.1 registration and discovery]

Operation: create the AI_AGENT service, prepare static AgentCard metadata,
register one provider, and wait for one healthy instance.

Expected: the instance contains the three AgentCard metadata keys, schema
version `0.3`, interface protocol `0.2.5`, version `v1.0.0`, registration
port `1`, and an empty instance protocol.

### [case 1.2 v0 message/send]

Operation: invoke one direct message, one failed Task, and one HTTP 403
response through `message/send`.

Expected: the direct message returns `v0|hello`; the failed Task and HTTP 403
still produce one completion observation each.

### [case 1.3 v0 message/stream]

Operation: invoke one direct-message stream and one HTTP 503 stream setup
through `message/stream`.

Expected: the successful stream returns `v0|stream`; the HTTP 503 response
still produces one completion observation.

### [case 1.4 Pull monitoring]

Operation: close the resolver to drain its reporter, then scrape the SDK Pull
endpoint until the expected v2 window is published.

Expected: five label groups and 35 samples:

| Method | Result | Code | Total | Success | 4xx | 5xx |
| --- | --- | --- | --- | --- | --- | --- |
| `message/send` | success | `0` | 1 | 1 | 0 | 0 |
| `message/send` | fail | `-1` | 1 | 0 | 0 | 0 |
| `message/send` | fail | `403` | 1 | 0 | 1 | 0 |
| `message/stream` | success | `0` | 1 | 1 | 0 | 0 |
| `message/stream` | fail | `503` | 1 | 0 | 0 | 1 |

Each group contains all seven v2 metrics. The test compares total, success,
4xx, 5xx, total duration, maximum duration, and minimum duration with the
completion values captured before they entered the SDK.

## Run Locally Against Real Polaris

The suite uses Pull mode, so it does not require the updated Pushgateway:

```bash
POLARIS_SERVER=193.112.239.40 \
go test -tags=integration -count=1 -v ./integration/a2a-v0
```

The cloud package contains `a2a-v0.test`; run it with the same environment:

```bash
POLARIS_SERVER=193.112.239.40 \
integration/bin/linux-amd64/a2a-v0.test \
  -test.count=1 -test.v -test.timeout=10m
```

The test creates and removes its run-scoped service. Use a new
`POLARIS_E2E_RUN_ID` for an independent run.

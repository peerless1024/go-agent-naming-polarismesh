English | [Chinese](README.zh_CN.md)

# A2A and MCP Call Monitoring

One caller discovers Agent B and an MCP server through Polaris. It makes
one unary and one streaming A2A call, plus two MCP tool calls. Enable
`global.statReporter` on the caller only. No LLM key is needed.

## Start the Providers

Run from the repository root. Set `POLARIS_SERVER` in each terminal and use the
existing provider examples' registration, discovery, and Console token settings
if authentication is enabled. Polaris must support AgentCard registration and
MCP Service Contracts. If auto-creation is disabled, create the
`go-agent-naming-examples` namespace and the `AI_AGENT` service
`trpc.polaris.examples.monitoring.agent` in Console first. Use one healthy
instance per target service when checking exact counts.

```bash
export POLARIS_SERVER=your-polaris-host

# Terminal 1: Agent B
go run ./examples/a2a-agentcard/provider -role agent-b \
  -namespace go-agent-naming-examples \
  -service trpc.polaris.examples.monitoring.agent

# Terminal 2: MCP server with get_weather and add
go run ./examples/mcp/server -service trpc.polaris.examples.monitoring.mcp
```

## Pull: Check Metric Values

```bash
# Terminal 3: caller
go run ./examples/monitoring -config examples/monitoring/pull.yaml

# Terminal 4: after the caller completes, poll and inspect the first samples
curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
```

- A2A: `callee_instance_type="agent"`, one success each for `SendMessage` and
  `SendStreamingMessage`.
- MCP: `callee_instance_type="mcp"` with `callee_method="tools/call"`.
  `get_weather` and `add` form separate `callee_tool` series, each with total 1
  and success 1.
- `callee_instance` is the host:port of the selected Polaris instance. An A2A
  registration port need not be the AgentCard HTTP port.
- v2 exports seven metrics: total, success, 4xx, 5xx, total duration, maximum
  duration, and minimum duration. `upstream_rq_timeout` is the total duration;
  all durations use decimal milliseconds. The example uses a 15-second interval,
  and later idle periods remove the samples.

## Push: Confirm Delivery

Stop the Pull caller and restart it in terminal 3 with a reachable Pushgateway:

```bash
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
go run ./examples/monitoring -config examples/monitoring/push.yaml
```

Confirm that the gateway receives
`PUT /metrics/v2/job/polaris-client/callee_instance_type/mcp` and
`PUT /metrics/v2/job/polaris-client/callee_instance_type/agent`, each returning
HTTP 200 or 202 with a matching `X-Polaris-Metrics-Accepted-Batch-ID` header.
The request headers carry the v2 version, SDK context ID, batch ID, and UTC
completion minute. Use the receipt and the exported Barad data to verify delivery
and aggregation, respectively.
A successful application call, client startup, or absence of error logs does
not prove delivery.

Stop the caller with `Ctrl+C` in either mode. It registers no services; the SDK
attempts to delete its v1 Push grouping key at shutdown. Stop the two providers
with `Ctrl+C` to deregister their instances. If deleting services or Service
Contracts, delete only the two monitoring services created for this run. See the
[monitoring integration tests](../../integration/monitoring/test.md) for
automated checks, failure cases, and SDK limitations.

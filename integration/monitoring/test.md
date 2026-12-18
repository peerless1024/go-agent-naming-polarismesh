English | [Chinese](test.zh_CN.md)

# Call Monitoring Integration Tests

```bash
go test -race -count=1 -v ./integration/monitoring
# Run either mode alone
go test -v ./integration/monitoring -run '^TestPullCallMetrics$'
go test -v ./integration/monitoring -run '^TestPushCallMetrics$'
```

No `POLARIS_SERVER`, external gateway, or LLM key is required. Each test starts
the SDK's mock Polaris gRPC registry and two loopback HTTP fixtures on
ephemeral ports, with an isolated SDK context. The registry contains one
healthy instance each for `monitoring-test/monitored-agent` and
`monitoring-test/monitored-mcp`. The caller discovers them with the real
`ConsumerAPI`, makes calls through the A2A resolver and MCP pool, and reports
through the real Polaris Prometheus plugin. Local fixtures are closed when
the test ends; no remote services are registered.

## Pull

Issue known calls, then poll the caller's real `GET /metrics` until aggregation.

- A2A: two unary successes, one streaming success, and one HTTP 403.
- MCP: one success on each of two tools, one HTTP 403 and one HTTP 503 on
  the same tool, and an HTTP 200 tool failure with `isError=true`.
- Expect exactly eight series: Agent `SendMessage` success,
  `SendStreamingMessage` success, and `SendMessage` 403; MCP `search` success,
  `lookup` success, `search` 403, `search` 503, and `lookup` tool error. Every
  sample must contain the `callee_tool` label key; Agent values are empty.
- Valid MCP Tool names are preserved. Empty, control-character, overlong, and
  cardinality-overflow names use stable aggregate labels in the Pool unit tests.
- Check namespace, service, instance, instance type, method, Tool, result, result
  code, and all seven metric values. Agent uses `agent`; MCP keeps
  `callee_method=tools/call`.
- The seven metrics are `upstream_rq_total`, `upstream_rq_success`,
  `upstream_rq_4xx`, `upstream_rq_5xx`, `upstream_rq_timeout` (total duration),
  `upstream_rq_max_timeout`, and `upstream_rq_min_timeout`. Expected durations
  use the nanosecond values passed to the SDK and are exported as decimal
  milliseconds.
- Discovery, initialization, and tool listing must not add samples.
- Task submissions larger than 1 MiB remain sendable and are intentionally not
  inspected for HTTP status.

## Push

Issue A2A and MCP calls. Wait for two v2 batches at a local Pushgateway-compatible
receiver, under `/metrics/job/polaris-client/callee_instance_type/mcp` and
`/metrics/job/polaris-client/callee_instance_type/agent`.

- Parse the version, SDK context ID, batch ID, and UTC completion minute headers.
- Parse the Prometheus 0.0.4 Gauge body and check all seven metrics, the Tool
  label, service, and type isolation.
- The receiver returns HTTP 202 with `X-Polaris-Metrics-Accepted-Batch-ID` equal
  to the request batch ID; an empty request or shutdown `DELETE` does not count.
- The local suite does not verify a production gateway, Barad, persistent
  idempotency, deduplication retention, or real storage retention.

The suite requires the official
`github.com/polarismesh/polaris-go v1.8.1-0.20261218025301-613b84bd24c4`
revision directly, without a `polaris-go` `replace`. For a live deployment, see the
[monitoring example](../../examples/monitoring/README.md).

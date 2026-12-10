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
- Check namespace, service, instance, instance type, method, result, and
  return code. Discovery, initialization, and tool listing must not add samples.
- Check total, success, mean duration, and max duration per series. Expected
  durations are computed from the millisecond values passed to the SDK,
  without assuming a fixed wall-clock round-trip time.

## Push

Issue A2A and MCP calls. Wait for the SDK to send a non-empty
`PUT /metrics/job/polaris-client/instance/<id>` for this SDK context to a local
Pushgateway-compatible receiver. An HTTP 202 from that receiver is enough;
no request, an empty request, or a shutdown `DELETE` does not count. This mode
does not compare metric values or verify a production gateway, Barad,
deduplication, or retention.

The suite uses the pinned `polaris-go v1.8.0`. MCP tools with the same instance
and outcome share `tools/call`; HTTP errors are reported via `callee_result_code`.
It does not validate `callee_tool`, separate 4xx/5xx metrics, minimum latency,
P99, or the newer Push grouping. For a live deployment, see the
[monitoring example](../../examples/monitoring/README.md).

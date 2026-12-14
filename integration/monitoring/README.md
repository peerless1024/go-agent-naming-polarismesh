# Real A2A and MCP Call Monitoring Verification

[English](README.md) | [中文](README.zh_CN.md)

This directory contains two complementary verification layers:

- `go test ./integration/monitoring` runs a self-contained regression suite
  with a mock Polaris gRPC registry and loopback HTTP fixtures.
- `run-local-pull.sh` and `run-cloud-push.sh` run the real example Agent,
  MCP Server, and monitoring caller against a real Polaris deployment.

The real runners do not require an LLM key. Agent B is deterministic and the
MCP Server exposes the deterministic `get_weather` and `add` tools.

## Files

| File | Purpose |
| --- | --- |
| `monitoring_test.go` | Local pull and push regression tests with mock Polaris and HTTP fixtures |
| `fixtures_test.go` | Loopback Agent, MCP, microservice, and mock Polaris fixtures |
| `lib.sh` | Shared remote setup, process, metric, cleanup, and archive helpers |
| `run-local-pull.sh` | Real Polaris verification through the caller's pull `/metrics` endpoint |
| `run-cloud-push.sh` | Real Polaris and Pushgateway verification through the two v2 groups |
| `cleanup.sh` | Stops an interrupted run and removes its owned remote resources |
| `pack-logs.sh` | Packages all recorded runs for transfer from a cloud host |
| `build-materials.sh` | Cross-compiles the three example binaries and builds a cloud bundle |

## What Each Layer Proves

| Layer | Polaris | Agent and MCP endpoints | Metrics sink |
| --- | --- | --- | --- |
| `go test` | In-process mock gRPC registry | `httptest` fixtures | Real SDK plugin with a local pull endpoint or Pushgateway-compatible receiver |
| `run-local-pull.sh` | Real Polaris | Real example binaries | Real caller `GET /metrics` |
| `run-cloud-push.sh` | Real Polaris | Real example binaries | Real Pushgateway v2 groups |

The real runners verify registration, discovery, AgentCard metadata, MCP
metadata, MCP Service Contract tools, A2A unary and streaming calls, MCP tool
calls, and the resulting v2 call metrics.

They do not verify production Pushgateway persistence, Barad ingestion,
retention, deduplication, or a production monitoring pipeline.

## Prerequisites

Local pull verification requires:

- Go 1.21 or newer.
- `bash`, `curl`, `jq`, `awk`, and `ps`.
- Network access to Polaris Discovery gRPC and Console HTTP.
- A Polaris deployment that supports AgentCard and MCP Service Contract.

The cloud bundle requires:

- `bash`, `curl`, `jq`, `awk`, and `ps`.
- `unzip` when the bundle is a ZIP archive.
- Network access to Polaris and the target Pushgateway.
- No Go toolchain.

## Polaris Configuration

`POLARIS_SERVER` is a host or IP without a port or URL scheme:

```bash
export POLARIS_SERVER=<polaris-host>
```

Default ports:

```text
Discovery gRPC: 8091
Console HTTP:   8090
```

Override them when needed:

```bash
export POLARIS_GRPC_PORT=8091
export POLARIS_HTTP_PORT=8090
```

Polaris authentication is disabled by default, so these variables are
optional:

```bash
export POLARIS_TOKEN=<discovery-token>
export POLARIS_SERVICE_TOKEN=<registration-token>
export POLARIS_CONSOLE_TOKEN=<console-token>
```

When they are unset, the scripts do not send an `X-Polaris-Token` header and
do not fail because a token is missing.

Tokens are read only from environment variables. They are not accepted as
command-line arguments and are not written to state files or packaged
materials.

## Local Pull Verification

Run from the repository root:

```bash
POLARIS_SERVER=<polaris-host> \
./integration/monitoring/run-local-pull.sh
```

The runner:

1. Builds the Agent provider, MCP Server, and monitoring caller when packaged
   binaries are not already available.
2. Ensures the namespace and two uniquely named services exist.
3. Starts one real Agent B and one real MCP Server on loopback.
4. Waits for one healthy instance of each service.
5. Verifies the MCP Service Contract exposes `get_weather` and `add`.
6. Runs the real monitoring caller.
7. Polls the caller's `GET /metrics` endpoint and verifies all call series.
8. Stops the processes and removes the two owned services by default.

Useful options:

```bash
./integration/monitoring/run-local-pull.sh \
  --polaris-server <polaris-host> \
  --namespace go-agent-naming-examples \
  --metrics-port 28081 \
  --metrics-interval 15s \
  --verify-timeout 90s
```

Use `--keep-remote` when the services must remain available for inspection.

### Pull Pass Criteria

The pull endpoint must contain exactly four call series and 28 call samples:

| Instance type | Method | Tool | Result |
| --- | --- | --- | --- |
| `agent` | `SendMessage` | empty | success |
| `agent` | `SendStreamingMessage` | empty | success |
| `mcp` | `tools/call` | `get_weather` | success |
| `mcp` | `tools/call` | `add` | success |

Each series must contain these seven metrics:

```text
upstream_rq_total
upstream_rq_success
upstream_rq_4xx
upstream_rq_5xx
upstream_rq_timeout
upstream_rq_max_timeout
upstream_rq_min_timeout
```

For each real example call:

- `upstream_rq_total` is `1`.
- `upstream_rq_success` is `1`.
- `upstream_rq_4xx` and `upstream_rq_5xx` are `0`.
- All three duration metrics are greater than zero.
- `callee_instance` is non-empty.
- Discovery, MCP initialization, and `tools/list` do not create call samples.

## Cloud Pushgateway Verification

Build the self-contained Linux bundle:

```bash
./integration/monitoring/build-materials.sh --target linux/amd64
```

The default output is:

```text
integration/monitoring/.build/dist/
  go-agent-naming-monitoring-linux-amd64.zip
```

Upload and unpack it on the cloud host:

```bash
unzip go-agent-naming-monitoring-linux-amd64.zip
cd go-agent-naming-monitoring
```

Run the push verification:

```bash
POLARIS_SERVER=<polaris-host> \
./run-cloud-push.sh \
  --pushgateway-address http://<pushgateway>:9091
```

The runner:

1. Deletes the existing Agent and MCP v2 Pushgateway groups to avoid stale
   samples.
2. Starts the real Agent and MCP example binaries.
3. Runs the real monitoring caller in push mode.
4. Reads both groups back from Pushgateway.
5. Verifies the expected metrics and labels.
6. Stops the processes, removes the owned Polaris services, and removes both
   Pushgateway groups by default.

Use `--keep-remote` and `--keep-pushgateway` when the resources must remain
available for inspection.

### Push Pass Criteria

The following Pushgateway groups must return HTTP 200:

```text
/metrics/job/polaris-client/callee_instance_type/agent
/metrics/job/polaris-client/callee_instance_type/mcp
```

The Agent group must contain two series:

```text
SendMessage
SendStreamingMessage
```

The MCP group must contain two series:

```text
tools/call, callee_tool="get_weather"
tools/call, callee_tool="add"
```

Each group must contain 14 samples: two series multiplied by seven metrics.
The real example makes successful calls only, so each series must report one
total, one success, zero 4xx, zero 5xx, and positive durations.

The local regression suite additionally verifies the v2 PUT headers against a
Pushgateway-compatible receiver. The real cloud runner proves delivery and
content through the actual group paths; it does not capture the original PUT
headers after Pushgateway accepts them.

`PUSHGATEWAY_TOKEN` is optional and is used only when the script reads or
deletes Pushgateway groups. The current caller configuration sends pushes to
the configured address without an authentication header. A Pushgateway that
requires authenticated writes needs an authenticated proxy or an SDK config
extension.

## Service Names and Cleanup

By default, each run creates:

```text
gan-monitor-<run-id>-agent
gan-monitor-<run-id>-mcp
```

The namespace defaults to `go-agent-naming-examples`. The run ID defaults to
the current timestamp and can be set with `--run-id`.

Services are created with an owner marker. Cleanup refuses to delete a service
with another owner or with instances that do not identify as the expected
Agent or MCP service.

The run scripts clean up automatically. For an interrupted run:

```bash
./integration/monitoring/cleanup.sh --latest --dry-run
./integration/monitoring/cleanup.sh --latest
```

Use `--run-id <id>` to select a specific recorded run.

## Logs and Evidence

Each run writes to:

```text
integration/monitoring/.logs/<run-id>-<mode>/
```

Important artifacts include:

- `run.log`
- Agent, MCP, and caller process logs
- Polaris instance and MCP Contract responses
- Pull or Pushgateway metric snapshots
- Metric verification output
- `state.env` and `processes.tsv` without tokens

Each run is archived automatically when `zip` is available, with a `.tar.gz`
fallback. Package all runs for transfer with:

```bash
./integration/monitoring/pack-logs.sh
```

## Provider Reachability

The Agent provider, MCP Server, and monitoring caller run on the same machine
and default to `127.0.0.1`. This is suitable when the caller runs on the same
host as the providers.

When the caller runs on another machine, set a reachable advertise host:

```bash
./run-local-pull.sh --host <reachable-provider-ip>
```

The Agent Polaris registration port remains `1`; the actual A2A HTTP endpoint
is published through the AgentCard. The MCP instance registers its real
listener port and `mcp-endpoint-path`.

## Troubleshooting

### Registration or Console request fails

Check:

- `POLARIS_SERVER` contains only a host or IP.
- Discovery and Console ports are reachable.
- Console and registration tokens are set only when authentication is enabled.
- The target namespace can be created or already exists.

### Agent or MCP process exits before registration

Inspect the corresponding process log in the run directory. Confirm the
provider host is reachable from the caller and that no required port is
already occupied.

### MCP Contract is missing

Confirm the Polaris deployment supports MCP Service Contract and the MCP
Server logged a successful registration. The runner requires a type `mcp`,
protocol `mcp-streamable-http`, version `1.0.0` contract with `get_weather`
and `add`.

### Pull metrics time out

Confirm the caller logged `Calls completed`, the metrics port is reachable,
and the collection interval has elapsed. The default interval is 15 seconds
and the default verification timeout is 90 seconds.

### Pushgateway metrics time out

Confirm:

- The Pushgateway address is reachable from the cloud host.
- The SDK can write to it without authentication, or an authenticated proxy is
  used.
- The two v2 group paths return HTTP 200 after the first push interval.
- Existing groups were not protected from the initial cleanup DELETE.

## Related Documentation

- [Local regression test guide](test.md)
- [Chinese local regression test guide](test.zh_CN.md)
- [Runnable monitoring example](../../examples/monitoring/README.md)
- [Chinese runnable monitoring example](../../examples/monitoring/README.zh_CN.md)

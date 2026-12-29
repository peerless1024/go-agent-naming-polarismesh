# Real A2A and MCP Call Monitoring Verification

English | [中文](README.zh_CN.md)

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
| `run-cloud-push.sh` | Real Polaris and v2 PUTs accepted by Pushgateway |
| `cleanup.sh` | Stops an interrupted or retained run and removes its owned remote resources |
| `pack-logs.sh` | Packages all recorded runs for transfer from a cloud host |
| `build-materials.sh` | Cross-compiles example and scenario binaries and builds a cloud bundle |
| `scenario.sh` | Mixed failure and latency scenario helpers |
| `cmd/scenario-endpoints/` | Scenario-aware Agent and MCP endpoints registered in real Polaris |
| `cmd/scenario-caller/` | Caller that drives fast, slow, 403, 503, and tool-error cases |
| `cmd/push-relay/` | Forwards the caller's v2 PUTs to the target gateway and records acceptance markers |

## What Each Layer Proves

| Layer | Polaris | Agent and MCP endpoints | Metrics sink |
| --- | --- | --- | --- |
| `go test` | In-process mock gRPC registry | `httptest` fixtures | Real SDK plugin with a local pull endpoint or Pushgateway-compatible receiver |
| `run-local-pull.sh` | Real Polaris | Real example binaries | Real caller `GET /metrics` |
| `run-cloud-push.sh` | Real Polaris | Real example binaries | Run-specific records of PUTs accepted by Pushgateway |

The real runners verify registration, discovery, AgentCard metadata, MCP
metadata, MCP Service Contract tools, A2A unary and streaming calls, and MCP
tool calls. Local Pull verifies the exported metric content. Cloud Push only
verifies that Pushgateway accepts Agent and MCP batches.

They do not verify production Pushgateway persistence, Barad ingestion,
retention, deduplication, or a production monitoring pipeline.

## Metric Semantics

All seven v2 metrics are aggregated per label group and collection window.
Windows are sealed and reset after each pull or push cycle, so the values are
not cumulative across intervals.

| Metric | Meaning |
| --- | --- |
| `upstream_rq_total` | Number of logical calls in the group |
| `upstream_rq_success` | Calls whose SDK result status is success |
| `upstream_rq_4xx` | Calls whose actual HTTP status is 400 through 499 |
| `upstream_rq_5xx` | Calls whose actual HTTP status is 500 through 599 |
| `upstream_rq_timeout` | Sum of all valid call durations in the group |
| `upstream_rq_max_timeout` | Maximum single-call duration in the group |
| `upstream_rq_min_timeout` | Minimum single-call duration in the group |

Despite its historical name, `upstream_rq_timeout` is **total duration**, not
a timeout counter. All three duration metrics are exported as fractional
milliseconds.

For two successful calls taking 20 ms and 120 ms in the same label group:

```text
upstream_rq_total       2
upstream_rq_success     2
upstream_rq_timeout     140
upstream_rq_max_timeout 120
upstream_rq_min_timeout 20
```

For one call taking 40 ms, total, maximum, and minimum duration are all 40.

Status classification uses the actual HTTP status, not the business return
code:

- HTTP 403: `total=1`, `success=0`, `4xx=1`, `5xx=0`.
- HTTP 503: `total=1`, `success=0`, `4xx=0`, `5xx=1`.
- HTTP 200 with an MCP `isError=true` result: `total=1`, `success=0`,
  `4xx=0`, `5xx=0`.

Only non-nil, non-negative delays are valid duration samples. A group without
valid duration samples exports `upstream_rq_timeout=0` and omits the maximum
and minimum duration series.

## Prerequisites

Local pull verification requires:

- Go 1.21 or newer.
- `bash`, `curl`, `jq`, `awk`, `cmp`, and `ps`.
- Network access to Polaris Discovery gRPC and Console HTTP.
- A Polaris deployment that supports AgentCard and MCP Service Contract.

The cloud bundle requires:

- `bash`, `curl`, `jq`, `awk`, `cmp`, and `ps`.
- `unzip` when the bundle is a ZIP archive.
- Network access to Polaris and a Pushgateway that accepts the existing v2
  group paths with HTTP 200/202. Persistence, deduplication, and
  completion-minute aggregation remain separate gateway-side checks.
- No Go toolchain.

The build machine requires:

- Go 1.21 or newer with access to the dependencies pinned in `go.mod`.
- `jq`, and `zip` when the output is a ZIP archive.
- A target OS/CPU architecture that matches the cloud host.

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
6. Starts Pull capture, then runs the real monitoring caller.
7. Captures each distinct `GET /metrics` window while the round is running,
   merges the covered windows, and verifies all call series.

Each Pull response includes `X-Polaris-Metrics-Window-ID`. The runner uses
that ID, rather than metric content, to distinguish repeated scrapes of one
window from adjacent windows that happen to contain identical metrics.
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

## Mixed Failure and Latency Scenario

Use `--scenario mixed` to keep the real Polaris registration, discovery, A2A
resolver, MCP pool, and v2 metrics path while making endpoint responses
deterministic:

```bash
POLARIS_SERVER=<polaris-host> \
./integration/monitoring/run-local-pull.sh --scenario mixed
```

The scenario performs:

- Two successful Agent `SendMessage` calls with fast and slow responses.
- One successful Agent `SendStreamingMessage` call.
- One Agent HTTP 403 and one Agent HTTP 503.
- Two successful MCP `search` calls with fast and slow responses.
- One MCP `search` HTTP 403 and one MCP `search` HTTP 503.
- One MCP `lookup` call that returns HTTP 200 with `isError=true`.

Pull verification expects exactly eight series and 56 samples after merging
the windows covered by the round. The two multi-call success groups must
satisfy:

```text
upstream_rq_timeout > upstream_rq_max_timeout
upstream_rq_max_timeout > upstream_rq_min_timeout
upstream_rq_timeout >= upstream_rq_max_timeout + upstream_rq_min_timeout
```

Single-call groups must report equal total, maximum, and minimum duration.
Duration comparisons allow one nanosecond (`0.000001` ms) for the decimal
conversion from integer nanoseconds.

### Pull Pass Criteria

The merged pull result must contain exactly four call series and 28 call
samples:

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

## Packaging, Cloud Deployment, and Verification

### Two Bundles

| Bundle | Build command | Output | Entrypoint | What it verifies |
| --- | --- | --- | --- | --- |
| Monitoring bundle | `./integration/monitoring/build-materials.sh --target linux/amd64` | `integration/monitoring/.build/dist/go-agent-naming-monitoring-linux-amd64.zip` | `run-local-pull.sh`, `run-cloud-push.sh` | Pull metric content against real Polaris; whether a real gateway accepts v2 batches |
| Repository integration bundle | `./integration/build-materials.sh --target=linux/amd64`, or `make -C integration package TARGET=linux/amd64` | `integration/dist/go-agent-naming-integration-linux-amd64-bin-<YYYYMMDD-HHMMSS>.zip` | `integration/verify_all.sh` | Suites against real Polaris, `monitoring.test` regression, and real monitoring verification (Push by default; Pull/none optional) |

The integration bundle carries the test binaries, monitoring binaries
(`agent-provider`, `mcp-server`, `monitoring-caller`, `scenario-endpoints`,
`scenario-caller`, `push-relay`), and AgentCard provider/client under
`integration/bin/<os>-<arch>/`. `integration/verify_all.sh` runs the suites and
then real monitoring verification, defaulting to Push. Use
`--monitoring-mode=pull` or `--monitoring-mode=none` to change that behavior;
Push uses `--pushgateway-address`, then `POLARIS_PUSHGATEWAY_ADDRESS`, then
`http://<POLARIS_SERVER>:9091`. The monitoring-only bundle remains available for
focused monitoring runs at its root. The integration bundle is documented in
the [parent README](../README.md).

### Building the Monitoring Bundle

Run from the repository root:

```bash
./integration/monitoring/build-materials.sh --target linux/amd64
```

The default output is:

```text
integration/monitoring/.build/dist/
  go-agent-naming-monitoring-linux-amd64.zip
```

The script prints the output path, size, file count, and sha256, and verifies
the archive with `unzip -tq` when `unzip` is available. Useful options:

| Option | Purpose |
| --- | --- |
| `-o, --output PATH` | Custom output path, must end with `.zip` or `.tar.gz` |
| `--target OS/ARCH` | Binary target, default `linux/amd64`, also settable with `POLARIS_MONITORING_PACKAGE_TARGET` |
| `--clean` | Only remove `.build/dist` |
| `GO_BIN` | Go binary to use |

The bundle contains:

- `bin/`: `agent-provider`, `mcp-server`, `monitoring-caller`,
  `scenario-endpoints`, `scenario-caller`, and `push-relay`, all statically
  built with `CGO_ENABLED=0`.
- Runner scripts: `lib.sh`, `scenario.sh`, `run-local-pull.sh`,
  `run-cloud-push.sh`, `cleanup.sh`, `pack-logs.sh`, and
  `lib/cleanup_common.sh`.
- `README.md`, `README.zh_CN.md`, `USAGE.txt`, and `PACKAGE-INFO.txt`.

Tokens and runtime addresses are not included. `PACKAGE-INFO.txt` records the
branch, commit, `git_dirty`, and target. Building from a clean worktree yields
`git_dirty=no`, which ties a result to a specific commit. Rebuild the bundle
after the dependency pins in `go.mod` change.

### Upload and Unpack

```bash
unzip go-agent-naming-monitoring-linux-amd64.zip
cd go-agent-naming-monitoring
cat PACKAGE-INFO.txt
command -v bash curl jq awk cmp ps
```

The cloud host does not need a Go toolchain.

### Cloud Verification Order

1. **Self-contained monitoring regression** (integration bundle root, no
   Polaris):

   ```bash
   integration/bin/linux-amd64/monitoring.test -test.count=1 -test.v -test.timeout=10m
   ```

   This is the prebuilt `go test ./integration/monitoring` with the in-process
   mock Polaris and loopback fixtures. `TestPullCallMetrics` checks exactly
   eight series and seven metrics, and `TestPushCallMetrics` parses the exact
   Prometheus text for all seven metrics, labels, batch headers, values, and
   Agent/MCP isolation. Exit code 0 means pass.

2. **Full suite set against real Polaris** (integration bundle root):

   ```bash
   export POLARIS_SERVER=your-polaris-host
   bash integration/verify_all.sh --run-id=cloud-verify-01
   ```

   Runs a2a, a2a-auto-discovery, mcp, skill, a2a-agentcard, a2a-v0, monitoring,
   and harness in order, then runs real monitoring verification
   (`run-cloud-push.sh` by default). The Polaris server must support Agent
   discovery. The runner checks the package target and writes the aggregate log
   to `integration/.logs/<run-id>.log`. Monitoring invoked through
   `verify_all.sh` uses `POLARIS_E2E_NAMESPACE` (default
   `go-agent-naming-e2e`) via `--namespace`, not the standalone monitoring
   default `go-agent-naming-examples`.

3. **Real pull metric content** (monitoring bundle root):

   ```bash
   POLARIS_SERVER=<polaris-host> ./run-local-pull.sh --scenario mixed
   ```

   Pass criteria are the Pull Pass Criteria and mixed scenario requirements
   below: exactly four series and 28 samples for `success`, and exactly eight
   series and 56 samples for `mixed`.

4. **Real gateway push acceptance** (monitoring bundle root):

   ```bash
   POLARIS_SERVER=<polaris-host> \
   ./run-cloud-push.sh --scenario mixed \
     --pushgateway-address http://<pushgateway>:9091
   ```

   `--scenario mixed` sends the same failure and latency calls through the
   gateway. The cloud pass criteria remain remote acceptance, detailed in the
   next section.

   Keep the relay, providers, and caller running after acceptance:

   ```bash
   POLARIS_SERVER=<polaris-host> \
   ./run-cloud-push.sh --keep-processes \
     --pushgateway-address http://<pushgateway>:9091
   ```

   `--keep-processes` starts the processes with `nohup`, retains the Agent
   and MCP services, skips the run archive, and exits after Pushgateway
   accepts both batches. Stop them later with `cleanup.sh`.

   `--keep-processes` also works with `run-local-pull.sh`, and retained callers
   serve a loopback replay endpoint:

   ```bash
   POLARIS_SERVER=<polaris-host> \
   ./run-local-pull.sh --keep-processes

   curl -sS -X POST http://127.0.0.1:18080/trigger
   curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
   ```

   Each `POST /trigger` replays one round of calls on the retained caller's SDK
   context, so the next Pull window reports one more round of call metrics. Use
   `--trigger-addr HOST:PORT` to change the address. The endpoint binds loopback
   only. `cleanup.sh --run-id <id>-pull` stops the retained processes and removes
   the owned services.

### Real Gateway Push Pass Criteria

The runner creates two Polaris services with a unique owner marker and starts
the providers and the caller. Its loopback relay forwards the caller's actual
v2 PUTs to the configured gateway. It records the original body and batch
metadata in `push-receipts/` after the gateway returns HTTP 200 or 202.
Duplicate batch IDs are recorded once. The raw records are retained for
troubleshooting and are not parsed or asserted by the cloud runner.

The remote gateway must expose these existing group paths:

```text
PUT /metrics/job/polaris-client/callee_instance_type/agent
PUT /metrics/job/polaris-client/callee_instance_type/mcp
```

Each accepted response is HTTP 200 or 202. Optionally set `PUSHGATEWAY_TOKEN`
to send a bearer token on forwarded PUTs.

The cloud run passes after both acceptance markers exist:

```text
push-agent.accepted.json
push-mcp.accepted.json
```

Each marker records the SDK context ID, batch ID, completion minute, gateway
status, and an optional matching gateway receipt. The runner does not validate
the Prometheus body in the cloud environment.

Metric content is validated locally by `go test ./integration/monitoring`.
`TestPushCallMetrics` parses the exact Prometheus text, checks all seven
metrics, labels, batch headers, values, and Agent/MCP isolation. Cloud raw
records remain available for manual inspection. Persistence and Barad queries
are separate gateway-side checks.

### Log Transfer and Cleanup

Monitoring bundle:

```bash
./pack-logs.sh
./cleanup.sh --latest --dry-run
./cleanup.sh --latest
```

Integration bundle:

```bash
bash integration/pack-logs.sh --run-id cloud-verify-01
bash integration/cleanup.sh --run-id cloud-verify-01 \
  --delete-service --force --polaris-server "$POLARIS_SERVER"
```

Run records and service ownership are described in Service Names and Cleanup
and Logs and Evidence below.

## Service Names and Cleanup

By default, each run creates:

```text
gan-monitor-<run-id>-agent
gan-monitor-<run-id>-mcp
```

When the monitoring scripts are run directly, the namespace defaults to
`go-agent-naming-examples`. When invoked through `integration/verify_all.sh`,
the runner passes `--namespace`, using `POLARIS_E2E_NAMESPACE` (default
`go-agent-naming-e2e`), so monitoring shares the suite namespace. The run ID
defaults to the current timestamp and can be set with `--run-id`.

Each run records its confirmed service ownership and uses a unique MCP
Contract version. Cleanup checks the owner marker again and targets only that
run's Contract version.

The run scripts clean up automatically. `--keep-processes` is the explicit
exception: it retains the processes and their services until cleanup. For an
interrupted or retained run:

```bash
./integration/monitoring/cleanup.sh --latest --dry-run
./integration/monitoring/cleanup.sh --latest
```

Use `--run-id <id>-pull` or `--run-id <id>-push` to select a recorded run.
Cleanup stops every process recorded in `processes.tsv`, verifies its identity,
removes the owned services, and then archives the run.

## Logs and Evidence

Each run writes to:

```text
integration/monitoring/.logs/<run-id>-<mode>/
```

Important artifacts include:

- `run.log`
- Agent, MCP, and caller process logs
- Polaris instance and MCP Contract responses
- Pull snapshots, or raw Push batch records and acceptance markers
- Metric verification output
- `state.env` and `processes.tsv` without tokens

Each completed run is archived automatically when `zip` is available, with a
`.tar.gz` fallback. Retained-process runs are archived by `cleanup.sh` after
the processes stop. Package completed runs for transfer with:

```bash
./integration/monitoring/pack-logs.sh
```

## Provider Reachability

The Agent provider, MCP Server, and monitoring caller run on the same machine
and the providers listen on and register the local IP that reaches Polaris, so
the caller reaches them through that address.

To advertise a different address, for example when the caller runs on another
machine, set it explicitly:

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
Server logged a successful registration. The runner looks for the version
recorded in `state.env`, protocol `mcp-streamable-http`, and tools
`get_weather` and `add` or `search` and `lookup`, depending on the scenario.

### Pull metrics time out

Confirm the caller logged `Calls completed`, the metrics port is reachable,
and the collection interval has elapsed. The default interval is 15 seconds
and the default verification timeout is 90 seconds.

### Pushgateway acceptance times out

Confirm:

- The group paths are reachable and the gateway accepts PUT requests.
- The SDK can write to it without authentication, or an authenticated proxy is
  used.
- The two v2 group paths return HTTP 200 or 202 after the first push interval.
- Inspect `push-relay.log` for forwarding and HTTP errors.

### Runner scripts cannot find monitoring binaries

The integration and monitoring bundles include the monitoring binaries, but a
source checkout must first run `make -C integration build` or
`make -C integration build-monitoring`. `run-local-pull.sh` and
`run-cloud-push.sh` look for `--bin-dir`, `integration/monitoring/bin`,
`integration/bin/<os>-<arch>`, and `integration/monitoring/.build/bin`, and
build with Go when none exists. On a cloud host without Go, use a matching
platform bundle or pass `--bin-dir`.

## Related Documentation

- [Local regression test guide](test.md)
- [Chinese local regression test guide](test.zh_CN.md)
- [Runnable monitoring example](../../examples/monitoring/README.md)
- [Chinese runnable monitoring example](../../examples/monitoring/README.zh_CN.md)
- [Integration cloud bundle guide](../README.md)

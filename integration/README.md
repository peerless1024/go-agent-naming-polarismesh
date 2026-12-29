English | [Chinese](README.zh_CN.md)

# Integration Tests

The remote AI Registry suites use the `integration` build tag. The monitoring
suite runs on loopback and is included in normal `go test ./...` without a
remote Polaris deployment.

| Suite | Real dependencies | Assertions |
| --- | --- | --- |
| [a2a](./a2a) | Polaris, loopback A2A | AgentCard metadata, discovery, unary call, streaming, cancellation, dynamic Agent search and invocation |
| [a2a real catalog](#real-agent-discovery) | Polaris type-filtered Agent catalog, loopback A2A | `polaris-go` `AgentDiscoveryAPI`, selected Agent invocation, invalidation, hop limit, lazy SubAgent handoff |
| [mcp](./mcp) | Polaris, loopback MCP | MCP metadata, Service Contract, discovery, Pool tool call |
| [skill](./skill) | Polaris Skill data plane, loopback A2A | Publish, install, repository assembly, `skill_load` model injection, and mounted Skill dynamic refresh verified through `/skill-list` and `/skill <name>` after Agent registration |
| [a2a-agentcard](./a2a-agentcard) | Polaris, loopback A2A | Registered Agent A calls two versioned Agent B instances; the provider's default mode validates the Polaris AI Registry AgentCard 1.0/0.3 multi-protocol enhancement |
| [a2a-v0](./a2a-v0) | Polaris, loopback A2A v0.2.5 | AgentCard 0.2.5 interface selection, v0 `message/send` / `message/stream`, completion reporting, and Pull metric accuracy |
| [monitoring](./monitoring) | Loopback fixtures only | Pull metric accuracy and successful Push delivery for A2A and MCP calls |

## Case Documentation

Each suite documents its processes, registered services, call relationships,
and verification method:

- [test.md](./test.md) (cloud deployment, full case catalog, and pass criteria)
- [a2a/test.md](./a2a/test.md)
- [mcp/test.md](./mcp/test.md)
- [skill/test.md](./skill/test.md)
- [a2a-agentcard/test.md](./a2a-agentcard/test.md)
- [a2a-v0/test.md](./a2a-v0/test.md)
- [monitoring/test.md](./monitoring/test.md)

The A2A, A2A v0, A2A AgentCard, and Skill suites use deterministic or scripted
models, not an external LLM. The MCP suite calls the MCP tool directly through
the adapter Pool. No LLM API key is required.

## Requirements

- Go 1.21+ on the machine that builds and packages the tests.
- A reachable Polaris deployment for the remote suites.
- Discovery gRPC, Console HTTP, and Skill gRPC endpoints.
- Permission to create services, instances, and Skills in a non-`default`
  namespace.
- A Polaris server that honors `SERVICES + SERVICE_TYPE_AI_AGENT` for the real
  Agent discovery runner.

Environment variables:

| Variable | Purpose | Default |
| --- | --- | --- |
| `POLARIS_SERVER` | Polaris host | required |
| `POLARIS_GRPC_PORT` | Discovery gRPC port | `8091` |
| `POLARIS_HTTP_PORT` | Console HTTP port | `8090` |
| `POLARIS_SKILL_GRPC_PORT` | Skill gRPC port | `8094` |
| `POLARIS_TOKEN` | Discovery token | empty |
| `POLARIS_CONSOLE_TOKEN` | Console token | fallback to `POLARIS_TOKEN` |
| `POLARIS_SKILL_TOKEN` | Skill token | fallback to `POLARIS_TOKEN` |
| `POLARIS_SERVICE_TOKEN` | Registration token | fallback to `POLARIS_TOKEN` |
| `POLARIS_E2E_NAMESPACE` | Test namespace | `go-agent-naming-e2e` |
| `POLARIS_E2E_RUN_ID` | Run identifier | timestamp + process ID |
| `POLARIS_E2E_TIMEOUT` | Per-operation timeout | `30s` |
| `POLARIS_PUSHGATEWAY_ADDRESS` | Pushgateway origin for push monitoring | `http://<POLARIS_SERVER>:9091` |
| `PUSHGATEWAY_TOKEN` | Optional Pushgateway bearer token | empty |
| `POLARIS_MONITORING_MODE` | Monitoring check: `push`, `pull`, or `none` | `push` |
| `POLARIS_MONITORING_SCENARIO` | Monitoring scenario: `success` or `mixed` | `success` |

Polaris authentication is disabled by default. Leave all token variables
unset for such deployments. Set `POLARIS_TOKEN` only when the target server
enables authentication. `POLARIS_CONSOLE_TOKEN` and `POLARIS_SERVICE_TOKEN`
are optional overrides and fall back to `POLARIS_TOKEN`.

## Run

Run the local monitoring suite without a server:

```bash
go test -race -count=1 -v ./integration/monitoring
```

Build every integration suite, AgentCard example, and monitoring binary before running:

```bash
make -C integration build
```

This writes `integration/bin/<os>-<arch>/`. `verify_all.sh` and
`run_retained.sh` only execute these binaries; they do not call `go test` or
`go build`. `verify_auto_discovery.sh` builds its dedicated binary when it is
missing, and the standalone monitoring runners build their binaries from a
source checkout when no packaged binary is present. Cloud packages already
contain these binaries and do not require Go.

```bash
export POLARIS_SERVER=your-polaris-host
bash integration/verify_all.sh
```

`verify_all.sh` runs the integration suites and then real monitoring
verification. Monitoring defaults to Push against
`http://$POLARIS_SERVER:9091`; override the gateway with
`--pushgateway-address`/`POLARIS_PUSHGATEWAY_ADDRESS`, choose Pull with
`--monitoring-mode=pull`, or skip it with `--monitoring-mode=none`.

Run one suite:

```bash
make -C integration build
POLARIS_SERVER=your-polaris-host \
  "integration/bin/$(go env GOOS)-$(go env GOARCH)/a2a.test" \
  -test.count=1 -test.v -test.timeout=10m
```

Running a test binary directly uses a temporary per-case runtime directory, so
its SDK logs and cache are removed with the test. Use `verify_all.sh` or
`run_retained.sh` when the per-case `log/` and `polaris/` directories must be
retained or packaged.

### Real Agent Discovery

`a2a.test` uses a test-local raw gRPC catalog so the existing A2A suite can
validate the server protocol independently of the SDK. Use the dedicated
runner to validate the real `polaris-go` `AgentDiscoveryAPI` from `go.mod`:

```bash
bash integration/verify_auto_discovery.sh \
  --server=your-polaris-host \
  --namespace=go-agent-naming-e2e \
  --run-id=local-auto-discovery-01
```

The runner builds `a2a-auto-discovery.test` with
`integration,polaris_agent_discovery` when the binary is missing. It registers
two real AI_AGENT providers, searches the server catalog, invokes only the
selected provider, and verifies candidate invalidation, hop limits, and lazy
SubAgent handoff. No LLM is used.

Local servers with non-default ports can use `--grpc-port` and `--http-port`:

```bash
bash integration/verify_auto_discovery.sh \
  --server=127.0.0.1 --grpc-port=18091 --http-port=18090
```

For an authenticated server, export `POLARIS_TOKEN` before the same command.
Set `POLARIS_CONSOLE_TOKEN` and `POLARIS_SERVICE_TOKEN` only when those APIs
use different credentials. The runner logs `auth=disabled` or
`auth=configured` without printing token values.

The run writes the aggregate log to
`integration/.logs/<run-id>-auto-discovery.log`. The test process runs in
`integration/.logs/<run-id>-auto-discovery-run/`, with stdout/stderr and
Polaris SDK logs in its `log/` directory and persisted LocalCache data in its
`polaris/` directory. A server that does not implement the type-filtered Agent
directory fails explicitly with `ErrCodeAgentDiscoveryUnsupported`; the runner
does not fall back to the raw catalog or a static Agent.

Build without a server:

```bash
make -C integration build
```

`verify_all.sh` also accepts:

| Flag | Effect |
| --- | --- |
| `--server=host` | Sets `POLARIS_SERVER` |
| `--namespace=name` | Sets `POLARIS_E2E_NAMESPACE` |
| `--run-id=id` | Sets `POLARIS_E2E_RUN_ID` |
| `--timeout=30s` | Sets per-operation timeout |
| `--bin-dir=DIR` | Uses a specific prebuilt binary directory |
| `--monitoring-mode=push|pull|none` | Monitoring verification; default `push` |
| `--monitoring-scenario=success|mixed` | Monitoring scenario; default `success` |
| `--pushgateway-address=URL` | Pushgateway origin for push monitoring; default `POLARIS_PUSHGATEWAY_ADDRESS` or `http://<server>:9091` |
| `-v` | Verbose test output |

## Cloud Package

This repository provides only the packaging step. Upload, deployment,
execution, and cleanup are owned by the cloud test workflow.

```bash
# Build and package all tests for the cloud:
make -C integration package TARGET=linux/amd64

# Equivalent direct script:
./integration/build-materials.sh --target=linux/amd64
```

The binary package is
`integration/dist/go-agent-naming-integration-linux-amd64-bin-<YYYYMMDD-HHMMSS>.zip`
(for example `go-agent-naming-integration-linux-amd64-bin-20261222-114300.zip`).
The build timestamp keeps repeated builds from overwriting earlier archives.
It contains all integration test executables, the monitoring binaries
(`agent-provider`, `mcp-server`, `monitoring-caller`, `scenario-endpoints`,
`scenario-caller`, `push-relay`), and the AgentCard provider/client examples, so
the cloud machine does not need Go. The target OS/architecture must match the
cloud machine. Binaries are statically built with `CGO_ENABLED=0`.

The package contains the integration tree, `PACKAGE-INFO.txt`, `Makefile`, and
these cloud entrypoints:

- `integration/verify_all.sh`
- `integration/verify_auto_discovery.sh`
- `integration/run_retained.sh`
- `integration/cleanup.sh`
- `integration/pack-logs.sh`

It also contains `a2a-auto-discovery.test`, compiled with
`integration,polaris_agent_discovery` and the `polaris-go` revision pinned in
`go.mod`.

`integration/verify_all.sh` runs the suites and then real monitoring
verification, defaulting to Push. Pass `--monitoring-mode=pull` for Pull or
`--monitoring-mode=none` to skip monitoring. Push uses
`--pushgateway-address`, then `POLARIS_PUSHGATEWAY_ADDRESS`, then the default
`http://<POLARIS_SERVER>:9091`.

The cloud machine needs `bash`, `curl`, `jq`, and `unzip`, plus network access
to Polaris. It does not need Go.

After cloud-side unpacking, use the existing entrypoints:

```bash
unzip go-agent-naming-integration-linux-amd64-bin-20261222-114300.zip  # use your build timestamp
cd go-agent-naming-integration
export POLARIS_SERVER=your-polaris-host
# Optional when the Pushgateway is not on http://$POLARIS_SERVER:9091:
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
bash integration/verify_all.sh --run-id=cloud-verify-01

# Monitoring mode examples:
bash integration/verify_all.sh --run-id=cloud-verify-pull --monitoring-mode=pull
bash integration/verify_all.sh --run-id=cloud-suites-only --monitoring-mode=none

# Real polaris-go AgentDiscoveryAPI validation:
bash integration/verify_auto_discovery.sh \
  --server="$POLARIS_SERVER" \
  --run-id cloud-auto-discovery-01

# Or retain selected suites:
bash integration/run_retained.sh \
  --run-id cloud-inspect-01 \
  --suite=a2a,a2a-auto-discovery,mcp,skill,a2a-agentcard,a2a-v0

# Package logs for return to the local machine:
bash integration/pack-logs.sh --run-id cloud-verify-01

# Cloud-side cleanup:
bash integration/cleanup.sh \
  --run-id <run-id> \
  --delete-service \
  --force \
  --polaris-server "$POLARIS_SERVER"
```

`verify_all.sh` writes the aggregate log to
`integration/.logs/<run-id>.log`. It lists the tests in each prebuilt suite and
starts one process per case. Each case runs in
`integration/.logs/<run-id>/<suite>/<case>/`, where `log/` contains that
process's stdout/stderr and Polaris SDK logs, while `polaris/` contains its
persisted LocalCache data. Independent AgentCard subtests also get separate
case directories. Child processes use a unique directory below that case's
`processes/` directory, with their own `log/` and `polaris/` directories.
After the suites it runs real monitoring verification via
`integration/monitoring/run-cloud-push.sh` by default (or
`run-local-pull.sh` for `--monitoring-mode=pull`), with monitoring logs under
`integration/.logs/<run-id>-push` or `<run-id>-pull`.

Aggregate verification routes
`TestA2AAutoDiscoverySearchInvalidationAndInvocation` to
`a2a-auto-discovery.test`, which is built with
`integration,polaris_agent_discovery` and uses the real
`polaris-go` `AgentDiscoveryAPI`. The same case is skipped in `a2a.test`, so
the raw gRPC catalog variant and the SDK-backed variant are not both run.

`verify_auto_discovery.sh` writes the aggregate log to
`integration/.logs/<run-id>-auto-discovery.log`. Its test process uses
`integration/.logs/<run-id>-auto-discovery-run/` with the same `log/` and
`polaris/` separation.

`run_retained.sh` uses `integration/.retained/<run-id>/<suite>/` with the same
per-process layout. Independent AgentCard multi-protocol subtests use separate
retained processes. `pack-logs.sh` collects all of these directories into
`integration/dist/go-agent-naming-logs-<run-id>.tar.gz`, adds run metadata, and
excludes retained token env files.

Polaris tokens are optional on the cloud machine and are required only when
the target server enables authentication. No token or access URL is embedded
by `build-materials.sh`.

## Retain Processes and Resources

Use the retained runner when services, Skills, or provider processes must stay
available for inspection after the assertions pass:

```bash
POLARIS_SERVER=your-polaris-host \
  bash integration/run_retained.sh \
  --run-id inspect-01 \
  --suite=a2a,a2a-auto-discovery,a2a-agentcard,a2a-v0,skill
```

Each selected suite runs in a detached process and blocks in keep mode after
its checks succeed. The run ID and retained process manifest are stored below
`integration/.retained/<run-id>/`. This command never performs cleanup.
Re-running the same run ID and suite reuses an existing KEEP job and an
already-published owned Skill; use a fresh run ID for an independent run.
Each retained suite and child process keeps its own `log/` and `polaris/`
directory below the run directory, so SDK logs and persisted cache files remain
available to `pack-logs.sh` while the run is retained and after it is stopped.

For cloud verification, prefer `run_retained.sh` over
`verify_auto_discovery.sh --keep`. The retained runner survives SSH
disconnection and returns after the KEEP marker. The A2A auto-discovery case
keeps its coordinator, two providers, SDK connections, heartbeats, and remote
registrations in one retained test process.
`--suite=skill` starts both `skill` (published explicit references) and
`skill-mounted` (registered Agent with manual mount and dynamic refresh)
retained processes; use `--suite=skill-mounted` to retain only the mounted case.

Stop the retained processes without requiring a Polaris endpoint:

```bash
bash integration/cleanup.sh \
  --run-id inspect-01 \
  --stop-processes
```

The command does not invoke the Console cleanup helpers. The retained test
receives SIGTERM and runs its normal `t.Cleanup`, so its run-scoped services
and instances are normally removed during the graceful stop. Use the full
cleanup command below only for resources left by an interrupted or force-killed
run.

Stop retained processes and delete the run-scoped remote resources together:

```bash
bash integration/cleanup.sh \
  --run-id inspect-01 \
  --delete-service \
  --force \
  --polaris-server "$POLARIS_SERVER"
```

## Cleanup Abandoned Runs

Normal tests clean their own services and Skills in `t.Cleanup`. If a test
process is killed before cleanup, the run ID printed at startup identifies the
remaining `gan-e2e-<run-id>-*` resources:

```bash
./integration/cleanup.sh \
  --run-id <run-id> \
  --delete-service \
  --dry-run \
  --polaris-server "$POLARIS_SERVER"

./integration/cleanup.sh \
  --run-id <run-id> \
  --delete-service \
  --force \
  --polaris-server "$POLARIS_SERVER"
```

The run-ID form removes the A2A service, MCP service and its Service Contract,
Skill Agent service, A2A AgentCard services, AgentCard multi-protocol services,
the two real-catalog Agent providers, and published Skill. Explicit
`--service` and `--skill` arguments can be added for a custom run.

## Resource Ownership

Every run creates uniquely named services and Skills containing the run ID.
The shared namespace is created if needed and is retained.

Each test deregisters its provider and deletes its own AI_AGENT or MCP_SERVER
service. The Skill test deletes the published Skill. Cleanup runs through
`t.Cleanup`, including after assertion failures, so a later unrelated run is
not affected.

These tests are not a replacement for a deployment release gate, remote CI,
or cross-version compatibility testing. A failed real-service precondition is
reported as a test failure, not hidden with a mock or skip.

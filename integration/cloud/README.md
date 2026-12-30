English | [Chinese](README.zh_CN.md)

# Integration Tests

The remote AI Registry suites use the `integration` build tag. The monitoring
suite runs on loopback and is included in normal `go test ./...` without a
remote Polaris deployment.

| Suite | Real dependencies | Assertions |
| --- | --- | --- |
| [a2a](../a2a) | Polaris, loopback A2A | AgentCard metadata, discovery, unary call, streaming, cancellation, dynamic Agent search and invocation |
| [a2a real catalog](#real-agent-discovery) | Polaris type-filtered Agent catalog, loopback A2A | `polaris-go` `AgentDiscoveryAPI`, selected Agent invocation, invalidation, hop limit, lazy SubAgent handoff |
| [mcp](../mcp) | Polaris, loopback MCP | MCP metadata, Service Contract, discovery, Pool tool call |
| [skill](../skill) | Polaris Skill data plane, loopback A2A | `skill/published`, `skill/mounted`, and `skill/console_agent`; all cases reuse one cloud-prepared shared Skill and verify `/skill-list` and `/skill <name>` |
| [a2a-agentcard](../a2a-agentcard) | Polaris, loopback A2A | Registered Agent A calls two versioned Agent B instances; the provider's default mode validates the Polaris AI Registry AgentCard 1.0/0.3 multi-protocol enhancement |
| [a2a-v0](../a2a-v0) | Polaris, loopback A2A v0.2.5 | AgentCard 0.2.5 interface selection, v0 `message/send` / `message/stream`, completion reporting, and Pull metric accuracy |
| [monitoring](../monitoring) | Loopback fixtures only | Pull metric accuracy and successful Push delivery for A2A and MCP calls |

## Case Documentation

Each suite documents its processes, registered services, call relationships,
and verification method:

- [test.md](./test.md) (cloud deployment, full case catalog, and pass criteria)
- [a2a/test.md](../a2a/test.md)
- [mcp/test.md](../mcp/test.md)
- [skill/test.md](../skill/test.md)
- [a2a-agentcard/test.md](../a2a-agentcard/test.md)
- [a2a-v0/test.md](../a2a-v0/test.md)
- [monitoring/test.md](../monitoring/test.md)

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
| `POLARIS_E2E_RUN_ID` | Run identifier | generated automatically (timestamp + process ID) |
| `POLARIS_E2E_TIMEOUT` | Per-operation timeout | `30s` |
| `POLARIS_E2E_ARCHIVE_DIR` | Output directory for the automatic log archive | `integration/cloud/dist` |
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

This writes `integration/bin/<os>-<arch>/`. `run-e2e.sh` and
`run-retained.sh` only execute these binaries; they do not call `go test` or
`go build`. `verify-auto-discovery.sh` builds its dedicated binary when it is
missing, and the standalone monitoring runners build their binaries from a
source checkout when no packaged binary is present. Cloud packages already
contain these binaries and do not require Go.

```bash
export POLARIS_SERVER=your-polaris-host
bash integration/cloud/run-e2e.sh
```

`run-e2e.sh` runs the integration suites and then real monitoring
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
its SDK logs and cache are removed with the test. Use `run-e2e.sh` or
`run-retained.sh` when the per-case `log/` and `polaris/` directories must be
retained or packaged.

### Real Agent Discovery

`a2a.test` uses a test-local raw gRPC catalog so the existing A2A suite can
validate the server protocol independently of the SDK. Use the dedicated
runner to validate the real `polaris-go` `AgentDiscoveryAPI` from `go.mod`:

```bash
bash integration/cloud/verify-auto-discovery.sh \
  --server=your-polaris-host \
  --namespace=go-agent-naming-e2e
```

The runner builds `a2a-auto-discovery.test` with
`integration,polaris_agent_discovery` when the binary is missing. It registers
two real AI_AGENT providers, searches the server catalog, invokes only the
selected provider, and verifies candidate invalidation, hop limits, and lazy
SubAgent handoff. No LLM is used.

Local servers with non-default ports can use `--grpc-port` and `--http-port`:

```bash
bash integration/cloud/verify-auto-discovery.sh \
  --server=127.0.0.1 --grpc-port=18091 --http-port=18090
```

For an authenticated server, export `POLARIS_TOKEN` before the same command.
Set `POLARIS_CONSOLE_TOKEN` and `POLARIS_SERVICE_TOKEN` only when those APIs
use different credentials. The runner logs `auth=disabled` or
`auth=configured` without printing token values.

The run writes the aggregate log to
`integration/cloud/.logs/<run-id>-auto-discovery.log`. The test process runs in
`integration/cloud/.logs/<run-id>-auto-discovery-run/`, with stdout/stderr and
Polaris SDK logs in its `log/` directory and persisted LocalCache data in its
`polaris/` directory. A server that does not implement the type-filtered Agent
directory fails explicitly with `ErrCodeAgentDiscoveryUnsupported`; the runner
does not fall back to the raw catalog or a static Agent.

Build without a server:

```bash
make -C integration build
```

`run-e2e.sh` also accepts:

| Flag | Effect |
| --- | --- |
| `--server=host` | Sets `POLARIS_SERVER` |
| `--namespace=name` | Sets `POLARIS_E2E_NAMESPACE` |
| `--run-id=id` | Optional explicit run ID; generated automatically when omitted |
| `--timeout=30s` | Sets per-operation timeout |
| `--bin-dir=DIR` | Uses a specific prebuilt binary directory |
| `--prepare-fixtures` / `--no-prepare-fixtures` | Prepare or reuse the shared Skill fixture (default enabled); skipping requires pre-set `POLARIS_SKILL_NAME`/`POLARIS_SKILL_VERSION` |
| `--fixture-timeout=SECONDS` | Shared Skill visibility timeout, default `60` |
| `--retain` | Keeps every test and monitoring process plus remote services, Skills, and monitoring resources until cleanup |
| `--monitoring-mode=push|pull|none` | Monitoring verification; default `push` |
| `--monitoring-scenario=success|mixed` | Monitoring scenario; default `success` |
| `--pushgateway-address=URL` | Pushgateway origin for push monitoring; default `POLARIS_PUSHGATEWAY_ADDRESS` or `http://<server>:9091` |
| `--no-archive` | Skip the automatic log archive; reports are still written |
| `-v` | Verbose test output |

## Cloud Package

This repository provides only the packaging step. Upload, deployment,
execution, and cleanup are owned by the cloud test workflow.

```bash
# Build and package all tests for the cloud:
make -C integration package TARGET=linux/amd64

# Equivalent direct script:
./integration/cloud/build-package.sh --target=linux/amd64
```

The binary package is
`integration/cloud/dist/go-agent-naming-integration-linux-amd64-bin-<YYYYMMDD-HHMMSS>.zip`
(for example `go-agent-naming-integration-linux-amd64-bin-20261222-114300.zip`).
The build timestamp keeps repeated builds from overwriting earlier archives,
and the extracted top-level directory uses the same timestamped archive name.
It contains all integration test executables, the monitoring binaries
(`agent-provider`, `mcp-server`, `monitoring-caller`, `scenario-endpoints`,
`scenario-caller`, `push-relay`), and the AgentCard provider/client examples, so
the cloud machine does not need Go. The target OS/architecture must match the
cloud machine. Binaries are statically built with `CGO_ENABLED=0`.

The package contains the integration tree, `PACKAGE-INFO.txt`, `Makefile`, and
these cloud entrypoints:

- `integration/cloud/run-e2e.sh`
- `integration/cloud/verify-auto-discovery.sh`
- `integration/cloud/run-retained.sh`
- `integration/cloud/cleanup.sh`
- `integration/cloud/pack-logs.sh`
- `integration/cloud/fixtures.sh`
- `integration/cloud/summarize-results.sh`
- `integration/cloud/lib.sh`

It also contains `a2a-auto-discovery.test`, compiled with
`integration,polaris_agent_discovery` and the `polaris-go` revision pinned in
`go.mod`.

`integration/cloud/run-e2e.sh` runs the suites and then real monitoring
verification, defaulting to Push. Pass `--monitoring-mode=pull` for Pull or
`--monitoring-mode=none` to skip monitoring. Push uses
`--pushgateway-address`, then `POLARIS_PUSHGATEWAY_ADDRESS`, then the default
`http://<POLARIS_SERVER>:9091`.

The cloud machine needs `bash`, `curl`, `jq`, and `unzip`, plus network access
to Polaris. It does not need Go.

### Shared Skill Fixture

Before running tests, `integration/cloud/run-e2e.sh` calls
`integration/cloud/fixtures.sh prepare` to prepare one shared Skill:

- With no `POLARIS_SKILL_NAME`, it creates and publishes
  `gan-e2e-<run-id>-shared-skill@1.0.0` with
  `POLARIS_SKILL_MARKER=marker-<run-id>` in its body.
- If `POLARIS_SKILL_NAME` (and optionally `POLARIS_SKILL_VERSION`) is set, the
  existing Skill is validated and reused, never created or deleted.
- `fixtures.sh` writes `POLARIS_SKILL_NAME`, `POLARIS_SKILL_VERSION`, and
  `POLARIS_SKILL_MARKER` to
  `integration/cloud/.logs/<run-id>/fixtures.env`; `run-e2e.sh` exports these
  to every test process. Skill cases only download, load, or mount that one
  shared Skill and no longer publish a Skill per case.
- Ownership state for the managed Skill is stored in
  `integration/cloud/.logs/<run-id>/fixtures.json` and verified for `owner`,
  `run_id`, `fixture_id`, and `activeVersion` before deletion. `--retain`
  keeps the fixture and state until `cleanup.sh --delete-services` cleans them.

After cloud-side unpacking, use the existing entrypoints:

```bash
unzip go-agent-naming-integration-linux-amd64-bin-20261222-114300.zip  # use your build timestamp
cd go-agent-naming-integration-linux-amd64-bin-20261222-114300
export POLARIS_SERVER=your-polaris-host
# Optional when the Pushgateway is not on http://$POLARIS_SERVER:9091:
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
# Run ID is generated and printed automatically:
bash integration/cloud/run-e2e.sh

# Monitoring mode examples:
bash integration/cloud/run-e2e.sh --monitoring-mode=pull
bash integration/cloud/run-e2e.sh --monitoring-mode=none

# Keep all test/monitoring processes and remote resources until cleanup:
bash integration/cloud/run-e2e.sh --retain

# Real polaris-go AgentDiscoveryAPI validation:
bash integration/cloud/verify-auto-discovery.sh --server="$POLARIS_SERVER"

# Or retain selected suites:
bash integration/cloud/run-retained.sh \
  --suite=a2a,a2a-dynamic-skill,a2a-auto-discovery,mcp,skill,skill-console,a2a-agentcard,agentcard-skill,a2a-v0

# Package logs for return to the local machine:
bash integration/cloud/pack-logs.sh --run-id <run-id>

# Cloud-side cleanup across all recorded runs:
bash integration/cloud/cleanup.sh --delete-services --force --polaris-server "$POLARIS_SERVER"

# Or clean one specific run:
bash integration/cloud/cleanup.sh --run-id <run-id> --delete-services --force --polaris-server "$POLARIS_SERVER"
```

`run-e2e.sh` writes the aggregate log to
`integration/cloud/.logs/<run-id>.log`. It lists the tests in each prebuilt suite and
starts one process per case. Each case runs in
`integration/cloud/.logs/<run-id>/<suite>/<case>/`, where `log/` contains that
process's stdout/stderr and Polaris SDK logs, while `polaris/` contains its
persisted LocalCache data. Independent AgentCard subtests also get separate
case directories. Child processes use a unique directory below that case's
`processes/` directory, with their own `log/` and `polaris/` directories.
After the suites it runs real monitoring verification via
`integration/monitoring/run-cloud-push.sh` by default (or
`run-local-pull.sh` for `--monitoring-mode=pull`), with monitoring logs under
`integration/cloud/.logs/<run-id>-push` or `<run-id>-pull`.

At the end of every run, including failed and `--retain` runs, the runner writes
and prints a complete execution report. The human-readable report is
`integration/cloud/.logs/<run-id>/analysis.txt`; machine-readable data is in
`manifest.json`, `summary.json`, each case's `<suite>/<case>/result.json`, and
`monitoring/result.json` plus `monitoring/summary.json` when monitoring runs.
The report records start/finish time, exit code, passed/failed totals, every
case's status, exit code, retained flag, duration and log path, and the
monitoring verification result with series/sample counts. Retained cases that
reach the `KEEP` marker are reported as passed with `retained=true`; cases that
exit before the marker or time out are reported with their failure code.

By default the runner also creates
`integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz` and its
`.sha256` checksum file after writing the report. Use `--no-archive` to skip
that step or `POLARIS_E2E_ARCHIVE_DIR` to choose another output directory.
`summarize-results.sh` can regenerate `summary.json` and `analysis.txt` from a
run directory; `pack-logs.sh` remains available for explicit repackaging.

Aggregate verification routes
`TestA2AAutoDiscoverySearchInvalidationAndInvocation` to
`a2a-auto-discovery.test`, which is built with
`integration,polaris_agent_discovery` and uses the real
`polaris-go` `AgentDiscoveryAPI`. The same case is skipped in `a2a.test`, so
the raw gRPC catalog variant and the SDK-backed variant are not both run.

`verify-auto-discovery.sh` writes the aggregate log to
`integration/cloud/.logs/<run-id>-auto-discovery.log`. Its test process uses
`integration/cloud/.logs/<run-id>-auto-discovery-run/` with the same `log/` and
`polaris/` separation.

`run-retained.sh` uses `integration/cloud/.retained/<run-id>/<suite>/` with the same
per-process layout. Independent AgentCard multi-protocol subtests use separate
retained processes. `pack-logs.sh` collects all of these directories into
`integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz`, adds run metadata, and
excludes retained token env files.

`run-e2e.sh --retain` launches each case as a detached process, waits for
its `KEEP` marker, and records the process manifest at
`integration/cloud/.retained/<run-id>/manifest.tsv`. Monitoring runs with
`--keep-processes`. The command returns while all test processes, providers,
monitoring processes, remote services, the shared Skill fixture and monitoring
resources remain active until `integration/cloud/cleanup.sh --delete-services`.

Polaris tokens are optional on the cloud machine and are required only when
the target server enables authentication. No token or access URL is embedded
by `build-package.sh`.

## Retain Processes and Resources

Use `run-e2e.sh --retain` when everything must remain available, or the
retained runner for a selected subset:

```bash
POLARIS_SERVER=your-polaris-host \
  bash integration/cloud/run-e2e.sh --retain

POLARIS_SERVER=your-polaris-host \
  bash integration/cloud/run-retained.sh \
  --suite=a2a,a2a-dynamic-skill,a2a-auto-discovery,mcp,skill,skill-console,a2a-agentcard,a2a-v0
```

Each selected suite runs in a detached process and blocks in keep mode after
its checks succeed. The run ID and retained process manifest are stored below
`integration/cloud/.retained/<run-id>/`. This command never performs cleanup.
Re-running the same run ID and suite reuses an existing KEEP job and an
already-published shared Skill fixture; use a fresh run ID for an independent run.
Each retained suite and child process keeps its own `log/` and `polaris/`
directory below the run directory, so SDK logs and persisted cache files remain
available to `pack-logs.sh` while the run is retained and after it is stopped.

For full cloud verification, prefer `run-e2e.sh --retain`; use
`run-retained.sh` for a subset, and avoid `verify-auto-discovery.sh --keep`.
Both retained modes survive SSH
disconnection and returns after the KEEP marker. The A2A auto-discovery case
keeps its coordinator, two providers, SDK connections, heartbeats, and remote
registrations in one retained test process.
`--suite=skill` starts `skill` (published), `skill-mounted` (pre-mounted),
`skill-console` (repeat calls reusing the installed cache), and
`a2a-dynamic-skill` (mounted after registration with dynamic refresh).
`--suite=a2a` also includes `a2a-dynamic-skill`, and `--suite=a2a-agentcard`
also includes `agentcard-skill`. All of these Skill scenarios reuse the one
shared Skill prepared by `run-retained.sh` instead of creating a
`<service>-skill@1.0.0` per case.

Stop the retained processes without requiring a Polaris endpoint:

```bash
bash integration/cloud/cleanup.sh \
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
bash integration/cloud/cleanup.sh --delete-services --force --polaris-server "$POLARIS_SERVER"
```

This stops recorded retained test and monitoring processes, cleans monitoring
Agent/MCP services and Contracts, and scans `fixtures.json` to clean the shared
Skill.
Before deleting a Skill it verifies `owner`, `run_id`, `fixture_id`, and
`activeVersion`. Add `--run-id` to scope cleanup to one run; without it,
cleanup scans every recorded run under `integration/cloud/.logs` and
`integration/cloud/.retained`.

## Cleanup Abandoned Runs

Normal tests clean their own services in `t.Cleanup`, while `run-e2e.sh`
cleans the shared Skill fixture on exit. If a test process is killed before
cleanup, the run ID printed at startup identifies the remaining
`gan-e2e-<run-id>-*` resources:

```bash
./integration/cloud/cleanup.sh \
  --run-id <run-id> \
  --delete-services \
  --dry-run \
  --polaris-server "$POLARIS_SERVER"

./integration/cloud/cleanup.sh \
  --run-id <run-id> \
  --delete-services \
  --force \
  --polaris-server "$POLARIS_SERVER"
```

The run-ID form removes the A2A service, MCP service and its Service Contract,
all Skill scenario services, A2A AgentCard services, AgentCard multi-protocol
and mounted-Skill services, the two real-catalog Agent providers, and
the shared Skill fixture. Explicit `--service` and `--skill` arguments can be added
for a custom run.

## Resource Ownership

Every run creates uniquely named services containing the run ID and prepares
one shared Skill fixture. The shared namespace is created if needed and is
retained.

Each test deregisters its provider and deletes its own AI_AGENT or MCP_SERVER
service; tests do not create or delete Skills. The cloud fixture records the
shared Skill in `fixtures.json`, and deletion re-verifies the remote `ext`
identity and ownership metadata. During `--retain`, the test process blocks
before `t.Cleanup`, so the shared Skill, services, and instances remain until
`cleanup.sh --delete-services` stops the processes and removes verified
residual resources. Cleanup also runs through `t.Cleanup`, including after
assertion failures, so a later unrelated run is not affected.

These tests are not a replacement for a deployment release gate, remote CI,
or cross-version compatibility testing. A failed real-service precondition is
reported as a test failure, not hidden with a mock or skip.

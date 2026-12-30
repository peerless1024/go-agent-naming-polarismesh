English | [Chinese](README.zh_CN.md)

# Integration Tests

The remote suites use the `integration` build tag. Cloud deployment scripts,
shared fixtures, packaging, log collection and cleanup live under
[`cloud/`](cloud/README.md).

| Suite | Real dependencies | Focus |
| --- | --- | --- |
| [a2a](./a2a) | Polaris, loopback A2A | AgentCard metadata, discovery, streaming, cancellation, Agent directory discovery, dynamic mounted Skill |
| [mcp](./mcp) | Polaris, loopback MCP | MCP metadata, Service Contract, discovery, Pool tool calls |
| [skill](./skill) | Polaris Skill data plane, loopback A2A | Shared published Skill loading, pre-mount, repeated calls and `skill_load` model injection |
| [a2a-agentcard](./a2a-agentcard) | Polaris, loopback A2A | Multi-version and multi-protocol AgentCard flows, mounted Skill exposed in AgentCard |
| [a2a-v0](./a2a-v0) | Polaris, loopback A2A v0.2.5 | v0.2.5 interface selection, unary/stream calls and Pull metrics |
| [monitoring](./monitoring) | Loopback fixtures only | Pull metric accuracy and Push delivery for A2A and MCP calls |

## Local Build And Run

```bash
make -C integration build
```

Binaries are written to `integration/bin/<os>-<arch>/`. For cloud-style
execution with isolated logs, shared fixtures, monitoring and cleanup use the
scripts in [`cloud/`](cloud/README.md).

The Skill scenarios reuse one published shared Skill and never create a Skill
per case. For direct test-binary runs, export the shared fixture values first:

```bash
export POLARIS_SERVER=your-polaris-host
export POLARIS_SKILL_NAME=<published-skill-name>
export POLARIS_SKILL_VERSION=<active-version>
```

Then run the prebuilt binary, for example:

```bash
"integration/bin/$(go env GOOS)-$(go env GOARCH)/skill.test" \
  -test.count=1 -test.v -test.timeout=10m
```

Remote runs require Discovery gRPC, Console HTTP and Skill gRPC. Tokens are
read only from environment variables:

| Variable | Purpose | Default |
| --- | --- | --- |
| `POLARIS_SERVER` | Polaris host | required |
| `POLARIS_GRPC_PORT` / `POLARIS_HTTP_PORT` / `POLARIS_SKILL_GRPC_PORT` | Endpoint ports | `8091` / `8090` / `8094` |
| `POLARIS_TOKEN` | Default SDK/Console/registration token | empty |
| `POLARIS_CONSOLE_TOKEN` / `POLARIS_SKILL_TOKEN` / `POLARIS_SERVICE_TOKEN` | Per-API token overrides | fall back to `POLARIS_TOKEN` |
| `POLARIS_E2E_NAMESPACE` | Test namespace | `go-agent-naming-e2e` |
| `POLARIS_E2E_TIMEOUT` | Per-operation timeout | `30s` |

## Cloud Documentation

- [Cloud README (English)](cloud/README.md)
- [云端测试说明（中文）](cloud/README.zh_CN.md)
- [Cloud test catalog and pass criteria](cloud/test.md)
- Per-suite process and assertion docs under each suite's `test.md` / `test.zh_CN.md`.

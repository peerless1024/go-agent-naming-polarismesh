English | [Chinese](README.zh_CN.md)

# Examples

These examples follow the runnable style of `trpc-agent-go`: one small Go
program per role, a real Agent Runner, and a real Polaris AI Registry. Most
roles use an LLM Agent; deterministic examples cover AgentCard fan-out, mounted
Skill reload, and monitoring replay.

| Example | What it demonstrates | LLM key |
| --- | --- | --- |
| [a2a](./a2a) | An LLM Agent served over A2A, registered with AgentCard metadata, discovered and called through Polaris | Yes |
| [mcp](./mcp) | An MCP server with a real Service Contract; an Agent discovers it through Polaris and uses its tools over A2A | Yes |
| [skill](./skill) | Publish a Skill; `agent` loads it with an LLM `skill_load`, while `dynamic-agent` needs no LLM and hot-reloads Skills mounted after registration | `agent`: yes; `dynamic-agent`: no |
| [a2a-agentcard](./a2a-agentcard) | Registered Agent A calls two live versions of registered Agent B without an LLM | No |
| [a2a-auto-discovery](./a2a-auto-discovery) | An LLM coordinator searches the Agent catalog and invokes a selected A2A Agent | Yes |
| [monitoring](./monitoring) | A2A and MCP call metrics from deterministic replay or an LLM Agent answering questions with MCP tools; Pull by default, Push optional | Optional |

The `a2a-agentcard` provider defaults to the Polaris AI Registry AgentCard
multi-protocol enhancement; explicit `-role agent-a|agent-b` selects the
multi-version flow.

## Prerequisites

- Go 1.21 or newer.
- A Polaris deployment with AI Registry, MCP Service Contract, and Skill
  Registry support.
- An OpenAI-compatible model endpoint for `a2a`, `mcp`, `skill/agent`,
  `a2a-auto-discovery`, and the monitoring question mode. `skill/dynamic-agent`
  and deterministic monitoring replay need no LLM key.

Common environment variables:

| Variable | Purpose | Default |
| --- | --- | --- |
| `POLARIS_SERVER` | Polaris host | required |
| `POLARIS_TOKEN` | Polaris SDK token and Console fallback token | empty |
| `POLARIS_SERVICE_TOKEN` | Instance registration token | empty |
| `POLARIS_CONSOLE_TOKEN` | Console token | fallback to `POLARIS_TOKEN` |
| `POLARIS_SKILL_TOKEN` | Skill token | fallback to `POLARIS_TOKEN` |
| `POLARIS_GRPC_PORT` | Discovery gRPC port for shell helpers and `examples/monitoring` | `8091` |
| `POLARIS_HTTP_PORT` | Console HTTP port for shell helpers and `examples/monitoring` | `8090` |
| `POLARIS_SKILL_GRPC_PORT` | Skill gRPC port for shell helpers | `8094` |
| `OPENAI_API_KEY` | Model API key | required by LLM examples |
| `OPENAI_BASE_URL` | OpenAI-compatible endpoint | provider default |
| `MODEL_NAME` | Model name | `deepseek-chat` |

The other Go examples take ports from flags instead: `-polaris-port` (default
`8091`), `-console-port` (default `8090`), and `-skill-port` (default `8094`)
where applicable. `POLARIS_CONSOLE_TOKEN` and `POLARIS_SKILL_TOKEN` fall back
to `POLARIS_TOKEN`; set `POLARIS_SERVICE_TOKEN` explicitly when instance
registration uses separate credentials.

All LLM examples use `openai.New` from `trpc-agent-go`, so the standard
`OPENAI_*` environment variables apply.

## Run

Every example has a README with the exact commands. For example:

```bash
export POLARIS_SERVER=your-polaris-host
export OPENAI_API_KEY=your-key
export OPENAI_BASE_URL=https://your-openai-compatible-endpoint/v1

go run ./examples/mcp/server
go run ./examples/mcp/agent
go run ./examples/mcp/client
```

The `a2a-agentcard` example has no model dependency:

```bash
./examples/a2a-agentcard/verify.sh --polaris-server "$POLARIS_SERVER"
```

`skill/dynamic-agent` also has no model dependency: publish the Skill, start the
dynamic Agent, and verify mounted Skill reload through `/skill-list` and
`/skill <name>`. See [examples/skill/README.md](./skill/README.md) for the full
flow.

The dynamic discovery coordinator requires the
`polaris_agent_discovery` build tag. The module requires the official
`github.com/polarismesh/polaris-go v1.8.1-0.20261225024342-65bb1dc0bee5`
revision (including Agent discovery, call monitoring, and
polarismesh/polaris-go#306). No `replace` is used and no local `go.work` is
required:

```bash
go run -tags=polaris_agent_discovery ./examples/a2a-auto-discovery/coordinator
```

## Cleanup

Each provider example directory and `examples/monitoring` have a `cleanup.sh`.
The monitoring question mode registers an `AI_AGENT` service, while its
deterministic replay registers no resources. `--dry-run` previews the configured
remote scope without writing. `--delete-service` removes the example's services
and, for the Skill example, the published Skill. `--force` skips the
confirmation prompt.

The `a2a-auto-discovery` coordinator only consumes existing Agents, registers
no remote resource, and has no cleanup script.

The `a2a`, `mcp`, and `skill` Agent/provider programs run in the foreground;
stop them with `Ctrl+C` before deleting remote resources.
`a2a-agentcard/verify.sh` tracks its detached Agent A/B processes, and
`a2a-agentcard/cleanup.sh --force` stops them.

```bash
./examples/a2a/cleanup.sh --dry-run
./examples/a2a/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"

./examples/mcp/cleanup.sh --dry-run
./examples/mcp/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"

./examples/skill/cleanup.sh --dry-run
./examples/skill/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"
```

The scripts verify service names, instance Agent/MCP identity, and the Skill
owner before deleting anything. `--dry-run` queries the real Console and never
writes.

## Integration

[`integration/`](../integration) contains automated real-service checks for
A2A (including v0.2.x and dynamic discovery), MCP, published and mounted Skill
flows, the registered `a2a-agentcard` flow, and call monitoring. They use
deterministic or scripted models, so they do not need an LLM key. See the
[integration guide](../integration/README.md). The local
[monitoring tests](../integration/monitoring/test.md) exercise both reporting
modes.

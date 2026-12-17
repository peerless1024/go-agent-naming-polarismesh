English | [Chinese](README.zh_CN.md)

# A2A and MCP Call Monitoring

`examples/monitoring` reports the seven v2 call metrics for A2A Agent calls and
MCP tool calls. It has two modes:

- **Question mode (LLM):** the process hosts an LLM Agent with MCP tools
  discovered through Polaris, registers it over A2A, and asks it questions
  through a built-in A2A caller. Each question reports the A2A Agent call and
  the MCP tool calls chosen by the model.
- **Deterministic replay mode:** the default when no question flag is set. It
  calls the configured Agent and MCP server with fixed requests and needs no
  LLM key. `integration/monitoring` and `POST /trigger` use this mode.

Only the caller side enables `global.statReporter`. Monitoring is Pull by
default (`-mode pull`) and can switch to Push (`-mode push`).

## LLM Configuration

Question mode calls an OpenAI-compatible model:

```bash
export POLARIS_SERVER=your-polaris-host
export OPENAI_API_KEY=your-key
export OPENAI_BASE_URL=https://your-openai-compatible-endpoint/v1
export MODEL_NAME=deepseek-chat   # optional
```

`-api-key`, `-base-url`, and `-model` override the environment variables. If
the endpoint does not require a key, `OPENAI_API_KEY` may stay empty.

## Question Mode

Start an MCP server that exposes `get_weather` and `add`:

```bash
go run ./examples/mcp/server -service trpc.polaris.examples.monitoring.mcp
```

Then ask a question:

```bash
go run ./examples/monitoring \
  -question "What is the weather in Shenzhen? Also calculate 19 + 23 with the available tools."
```

For each process start, question mode:

1. Discovers the MCP tools through Polaris.
2. Creates the `AI_AGENT` service when needed and registers the hosted LLM
   Agent under `-agent-service`.
3. Sends each question through the Polaris A2A resolver in the same process
   and SDK context.

The model answers with the MCP tools it selects, so one question normally
reports one A2A Agent call (`callee_instance_type="agent"`, `SendMessage`, or
`SendStreamingMessage` with `-stream`) and one MCP call per tool used
(`callee_instance_type="mcp"`, `callee_tool="get_weather"` or `"add"`). Both
call types share the same SDK context and appear together on the Pull endpoint
or in the same Push batches.

More question inputs:

```bash
# Ask more questions over loopback HTTP
go run ./examples/monitoring -chat-addr 127.0.0.1:18081
curl -sS -X POST http://127.0.0.1:18081/chat \
  -H 'Content-Type: application/json' \
  -d '{"message":"What is the weather in Shenzhen?"}'

# Read questions from stdin; /exit stops
go run ./examples/monitoring -interactive

# POST /trigger re-asks the last question (or a default question)
go run ./examples/monitoring \
  -question "What is the weather in Shenzhen?" \
  -trigger-addr 127.0.0.1:18080
curl -sS -X POST http://127.0.0.1:18080/trigger
```

`POST /chat` returns `{"status":"ok","reply":"..."}` (HTTP 409 while another
question is running, HTTP 500 on failure), and `GET /healthz` checks
readiness. Both `-chat-addr` and `-trigger-addr` bind loopback hosts only.
`-timeout` bounds each A2A call and the initial discovery; `-host`, `-port`,
`-registration-port`, and `-version` configure the hosted Agent.

Question mode registers the AI_AGENT instance while running and deregisters it
on exit; the AI_AGENT service and the MCP service used by the example stay in
Polaris. Delete them with the cleanup script or Console:

```bash
./examples/monitoring/cleanup.sh --dry-run
./examples/monitoring/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"
```

By default the script removes the AI_AGENT service
`trpc.polaris.examples.monitoring.agent` and the MCP service
`trpc.polaris.examples.monitoring.mcp` together with its Service Contract. If
you used custom service names, set `MONITORING_AGENT_SERVICE` and
`MONITORING_MCP_SERVICE`.

If auto-creation is disabled, create the
`go-agent-naming-examples` namespace and the `AI_AGENT` service
`trpc.polaris.examples.monitoring.agent` in Console first, or override them
with `-namespace` and `-agent-service`.

## Pull (Default) or Push

Pull mode is the default and serves metrics on `127.0.0.1:28081`:

```bash
curl -fsS http://127.0.0.1:28081/metrics | grep '^upstream_rq_'
```

`-metrics-port` changes the local port. The SDK publishes one window per
15-second interval; each window reports the calls it contains, and idle windows
remove the series. Scrape again after a question to see the next window.

To push instead, point at a Pushgateway:

```bash
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
go run ./examples/monitoring -mode push -question "What is the weather in Shenzhen?"
```

Push sends `PUT /metrics/job/polaris-client/callee_instance_type/agent` and
`.../mcp` batches with the v2 version, SDK context ID, batch ID, and UTC
completion minute headers. `-pushgateway-address` overrides the environment
variable. `-config path/to/file.yaml` loads an explicit SDK configuration
(`pull.yaml` or `push.yaml` in this directory) and overrides `-mode`.

Push v2 sets `pushGatewayBatchSemantics: true`. Use only a Polaris
Pushgateway that deduplicates batches and aggregates by completion minute. A
standard Pushgateway does not satisfy this contract, even when it returns HTTP
200 or 202.

## Deterministic Replay Mode

When `-question`, `-interactive`, and `-chat-addr` are all absent, the example
keeps its deterministic behavior and needs no LLM key. Start the two providers
and run the caller:

```bash
# Terminal 1: Agent B
go run ./examples/a2a-agentcard/provider -role agent-b \
  -namespace go-agent-naming-examples \
  -service trpc.polaris.examples.monitoring.agent

# Terminal 2: MCP server with get_weather and add
go run ./examples/mcp/server -service trpc.polaris.examples.monitoring.mcp

# Terminal 3: caller
go run ./examples/monitoring
```

Each round sends one unary and one streaming A2A call plus the `get_weather`
and `add` MCP tool calls. `-trigger-addr 127.0.0.1:18080` serves
`POST /trigger`, which replays one round on the same SDK context. Add
`-config examples/monitoring/push.yaml` and `POLARIS_PUSHGATEWAY_ADDRESS` to
push the deterministic rounds instead.

Stop the caller with `Ctrl+C`; stop the providers to deregister their
instances. Deterministic replay registers no services. The monitoring
integration suite uses this mode with `-config`; see the
[monitoring integration tests](../../integration/monitoring/test.md) for
automated checks, failure cases, and SDK limitations.

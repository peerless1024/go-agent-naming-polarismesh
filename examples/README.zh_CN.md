[English](README.md) | 中文

# 示例

这些示例沿用 `trpc-agent-go` 官方示例的写法：每个角色一个小型 Go 程序，
使用真实的 Agent Runner 和真实的北极星 AI Registry，重点展示 A2A、MCP 和
Agent Skill 如何组合使用。大多数角色使用 LLM Agent；确定性示例覆盖
AgentCard 多版本调用、动态挂载 Skill 刷新和监控回放。

| 示例 | 展示内容 | 是否需要 LLM key |
| --- | --- | --- |
| [a2a](./a2a) | LLM Agent 通过 A2A 暴露；写入 AgentCard 元数据；Client 经北极星发现并调用 | 需要 |
| [mcp](./mcp) | MCP Server 上报真实 Service Contract；Agent 经北极星发现 MCP 并通过 A2A 提供工具型 Agent | 需要 |
| [skill](./skill) | 发布 Skill；`agent` 用 LLM `skill_load` 加载，`dynamic-agent` 无需 LLM，在 Agent 注册后挂载 Skill 并动态热加载 | `agent` 需要；`dynamic-agent` 不需要 |
| [a2a-agentcard](./a2a-agentcard) | 已注册 Agent A 调用两个不同版本的已注册 Agent B，不需要 LLM | 不需要 |
| [a2a-auto-discovery](./a2a-auto-discovery) | LLM 协调者搜索 Agent 目录并调用选中的 A2A Agent | 需要 |
| [monitoring](./monitoring/README.zh_CN.md) | 确定性回放或通过 LLM Agent 提问产生 A2A、MCP 调用监控；默认 Pull，可切 Push | 可选 |

`a2a-agentcard` 的 Provider 默认验证北极星 AI 注册中心的 AgentCard
多协议增强场景；显式设置 `-role agent-a|agent-b` 才进入多版本调用流程。

## 前置条件

- Go 1.21 或更新版本。
- 支持 AI Registry、MCP Service Contract 和 Skill Registry 的北极星环境。
- `a2a`、`mcp`、`skill/agent`、`a2a-auto-discovery` 以及 monitoring 提问模式
  需要一个 OpenAI 兼容的模型服务；`skill/dynamic-agent` 和 monitoring 的确定性
  回放不需要 LLM key。

常用环境变量：

| 变量 | 用途 | 默认值 |
| --- | --- | --- |
| `POLARIS_SERVER` | 北极星地址 | 必填 |
| `POLARIS_TOKEN` | 北极星 SDK token 与 Console 回退 token | 空 |
| `POLARIS_SERVICE_TOKEN` | 实例注册 token | 空 |
| `POLARIS_CONSOLE_TOKEN` | Console token | 回退到 `POLARIS_TOKEN` |
| `POLARIS_SKILL_TOKEN` | Skill token | 回退到 `POLARIS_TOKEN` |
| `POLARIS_GRPC_PORT` | shell 辅助脚本与 `examples/monitoring` 使用的服务发现 gRPC 端口 | `8091` |
| `POLARIS_HTTP_PORT` | shell 辅助脚本与 `examples/monitoring` 使用的 Console HTTP 端口 | `8090` |
| `POLARIS_SKILL_GRPC_PORT` | shell 辅助脚本使用的 Skill gRPC 端口 | `8094` |
| `OPENAI_API_KEY` | 模型 API key | LLM 示例必填 |
| `OPENAI_BASE_URL` | OpenAI 兼容地址 | 模型提供方默认值 |
| `MODEL_NAME` | 模型名 | `deepseek-chat` |

其他 Go 示例的端口通过参数指定：`-polaris-port`（默认 `8091`）、
`-console-port`（默认 `8090`）、`-skill-port`（默认 `8094`）。
`POLARIS_CONSOLE_TOKEN` 与 `POLARIS_SKILL_TOKEN` 未设置时会回退到
`POLARIS_TOKEN`；实例注册使用独立凭证时需要显式设置 `POLARIS_SERVICE_TOKEN`。

LLM 示例统一使用 `trpc-agent-go` 的 `openai.New`，因此标准 `OPENAI_*`
环境变量直接生效。

## 运行

每个示例的 README 都给出了完整命令。例如：

```bash
export POLARIS_SERVER=your-polaris-host
export OPENAI_API_KEY=your-key
export OPENAI_BASE_URL=https://your-openai-compatible-endpoint/v1

go run ./examples/mcp/server
go run ./examples/mcp/agent
go run ./examples/mcp/client
```

`a2a-agentcard` 不依赖模型：

```bash
./examples/a2a-agentcard/verify.sh --polaris-server "$POLARIS_SERVER"
```

`skill/dynamic-agent` 也不依赖模型：先发布 Skill，再启动动态挂载 Agent，
通过 `/skill-list`、`/skill <name>` 验证挂载后热生效，完整步骤见
[examples/skill/README.zh_CN.md](./skill/README.zh_CN.md)。

动态发现协调者需要 `polaris_agent_discovery` 构建标签。模块已在 `go.mod`
中直接依赖官方 `github.com/polarismesh/polaris-go v1.8.1-0.20261225024342-65bb1dc0bee5`
（包含 Agent 发现、调用监控和 polarismesh/polaris-go#306），不使用 `replace`，
无需本机 `go.work`：

```bash
go run -tags=polaris_agent_discovery ./examples/a2a-auto-discovery/coordinator
```

## 清理

提供端示例目录和 `examples/monitoring` 都有 `cleanup.sh`；monitoring 提问模式会注册
`AI_AGENT` 服务，确定性回放不注册资源。
`--dry-run` 只预览配置的远端资源范围，不写入；
`--delete-service` 删除示例创建的服务，Skill 示例还会删除已发布 Skill；
`--force` 跳过确认提示。

`a2a-auto-discovery` 协调者只消费已有 Agent，不注册远端资源，因此没有清理脚本。

`a2a`、`mcp` 和 `skill` 的 Agent/Provider 程序以前台方式运行，删除远端资源前
请先用 `Ctrl+C` 停止进程。`a2a-agentcard/verify.sh` 会记录分离运行的 Agent A/B
进程，`a2a-agentcard/cleanup.sh --force` 负责停止这些进程。

```bash
./examples/a2a/cleanup.sh --dry-run
./examples/a2a/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"

./examples/mcp/cleanup.sh --dry-run
./examples/mcp/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"

./examples/skill/cleanup.sh --dry-run
./examples/skill/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"
```

脚本会先校验服务名、实例的 Agent/MCP 身份和 Skill owner，再执行删除。
`--dry-run` 只查询真实 Console，不写入。

## 集成测试

[`integration/`](../integration) 提供 A2A（含 v0.2.x 与动态发现）、MCP、
published 与 mounted Skill 流程、已注册 `a2a-agentcard` 链路以及调用监控的
真实服务自动验证。测试使用确定性或脚本化模型，因此不需要 LLM key。运行方式见
[集成测试说明](../integration/README.zh_CN.md)。两种监控模式的本地自动验证见
[监控测试](../integration/monitoring/test.zh_CN.md)。

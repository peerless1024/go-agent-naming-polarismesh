[English](README.md) | 中文

# 使用北极星发布的 Agent Skill

本目录包含两个 Agent 示例和一个 Skill 发布/调用配套示例：

- `agent/`：沿用 `trpc-agent-go` 官方 Skill 示例，使用 `SkillMode=names`
  固定安装一个已发布 Skill，并通过 LLM 的 `skill_load` 按需加载。
- `dynamic-agent/`：无 LLM 的确定性 Agent，使用 `SkillMode=mounted` 和周期
  刷新；启动时没有挂载 Skill，在 Console/管理 API 给 Agent 服务挂载 Skill 后
  无需重启即可通过 `/skill-list`、`/skill <name>` 使用新 Skill。
- `publish/`：向北极星发布示例 Skill；`client/`：通过北极星发现并调用 Agent。

发布的示例 Skill 包含 `SKILL.md`、参考文档和脚本。

## 前置条件

- Go 1.21 或更新版本。
- 支持 Skill Registry 和 AI Agent `extended_metadata` 挂载的北极星环境。
- 只有 `examples/skill/agent` 需要 OpenAI 兼容模型服务；
  `examples/skill/dynamic-agent` 不需要 LLM key。

```bash
export POLARIS_SERVER=your-polaris-host

# 仅 examples/skill/agent 需要：
export OPENAI_API_KEY=your-key
export OPENAI_BASE_URL=https://your-openai-compatible-endpoint/v1
```

## 固定 Skill Agent（需要 LLM）

```text
publish -> 北极星 Skill Registry
agent   -> SkillAPI.Install -> 安装文件 -> Runtime.SkillRepository
        -> llmagent.WithSkills -> skill_load -> A2A Server -> 北极星
```

发布 Skill：

```bash
go run ./examples/skill/publish
```

启动 Agent：

```bash
go run ./examples/skill/agent
```

通过北极星调用：

```bash
go run ./examples/skill/client
```

Client 会请求 Polaris greeting，Agent 应加载 `polaris-greeting` 并返回已发布
`SKILL.md` 中的标记。

`examples/skill/agent` 使用 `SkillMode=names` 指定一个明确的 Skill：

```go
cfg.SkillMode = adapterconfig.SkillModeNames
cfg.SkillRefs = []adapterconfig.SkillRef{{
    Namespace: "go-agent-naming-examples",
    Name:      "polaris-greeting",
    Version:   "1.0.0",
}}
cfg.SkillCacheDir = "./.skill-cache"
```

`Prepare` 会调用真实 Skill 数据面，安装固定版本，并返回标准的
`skill.Repository`。示例直接把它交给 `llmagent.WithSkills(repo)`，发布后
不会再从示例源码里复制 Skill 正文。

适配层还支持 `published` 模式（分页加载 namespace 内所有已发布 Skill）和
`mounted` 模式（读取 AI_AGENT 服务上的 `extended_metadata`）。固定 Agent
使用 `names`，让安装集合保持隔离且可复现。

## 动态挂载 Agent（不需要 LLM）

`examples/skill/dynamic-agent` 以 `SkillMode=mounted` 启动，并默认每
`500ms` 刷新一次已挂载 Skill。Agent 启动时先确保空的 `AI_AGENT` 服务存在，
再注册实例；此时没有任何挂载，`/skill-list` 返回 `No skills`。

终端 1 发布示例 Skill（默认 `polaris-greeting@1.0.0`）：

```bash
go run ./examples/skill/publish
```

终端 2 启动动态挂载 Agent：

```bash
go run ./examples/skill/dynamic-agent
```

终端 3 在挂载前调用 `/skill-list`，预期返回 `No skills`：

```bash
go run ./examples/skill/client \
  -service trpc.polaris.examples.dynamic-skill-agent \
  -stream=false \
  -message "/skill-list"
```

在 Polaris Console 的 `go-agent-naming-examples` namespace 中找到
`trpc.polaris.examples.dynamic-skill-agent`，进入「Skill 挂载」页面挂载
`polaris-greeting@1.0.0`（也可以通过 `AgentAPI.MountSkills` 等 Polaris 管理
API 写入同一 `extended_metadata`）。Provider 无需重启，等待一个刷新周期后
再次调用：

```bash
go run ./examples/skill/client \
  -service trpc.polaris.examples.dynamic-skill-agent \
  -stream=false \
  -message "/skill-list"
# 预期输出：polaris-greeting

go run ./examples/skill/client \
  -service trpc.polaris.examples.dynamic-skill-agent \
  -stream=false \
  -message "/skill polaris-greeting"
# 预期先输出 Skill 名称，再输出正文，包含：
# POLARIS_SKILL_GREETING=hello-from-1.0.0
```

其他消息会返回 `Echo: <message>`。动态 Agent 的实现要点：

```go
cfg.SkillMode = adapterconfig.SkillModeMounted
cfg.SkillListRefresh = 500 * time.Millisecond
cfg.SkillCacheDir = defaultSkillCache
// 不设置 SkillRefs / MountSkills：挂载完全由 Console 或管理 API 写入
```

Refresh 周期内 Runtime 通过真实 Polaris 读取 AI_AGENT 服务的挂载信息，
重新下载并原子替换 Repository；Agent 实例 ID、注册端口和业务端口保持不变。

## 清理

```bash
./examples/skill/cleanup.sh --dry-run
./examples/skill/cleanup.sh --force --delete-service --polaris-server "$POLARIS_SERVER"
```

脚本会同时清理 `skill-agent` 与 `dynamic-skill-agent` 两个 Agent 服务以及示例
Skill；删除 Skill 前会校验 `examples.owner` 字段。

## 常用参数

| 参数 | 所属示例 | 默认值 |
| --- | --- | --- |
| `-namespace` | 全部 | `go-agent-naming-examples` |
| `-skill` / `-skill-version` | `agent`、`publish` | `polaris-greeting` / `1.0.0` |
| `-service` | `agent` | `trpc.polaris.examples.skill-agent` |
| `-service` | `dynamic-agent` | `trpc.polaris.examples.dynamic-skill-agent` |
| `-skill-refresh` | `dynamic-agent` | `500ms` |
| `-skill-cache` | `agent`、`dynamic-agent` | 系统临时目录 |
| `-port` | `agent` / `dynamic-agent` | `18193` / `18194` |

发布、安装、`skill_load` 和模型请求注入的自动验证见
[Skill 集成测试](../../integration/skill/e2e_test.go)；其中
[`TestDynamicSkillMountAfterRegistration`](../../integration/a2a/dynamic_skill_e2e_test.go)
覆盖了与 `dynamic-agent` 对应的真实 Polaris 动态挂载链路。

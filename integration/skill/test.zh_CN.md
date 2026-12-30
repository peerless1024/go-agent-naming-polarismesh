[English](test.md) | 中文

# Skill 共享 Fixture、发布、挂载与动态刷新验证

本目录的 [e2e_test.go](e2e_test.go) 包含三个真实模式用例：

| 场景 | 测试函数 | Agent 服务 | Skill |
| --- | --- | --- | --- |
| `skill/published` | `TestPublishedSkillInstallAndModelInjection` | `gan-e2e-<run-id>-skill-published-agent` | 共用云端共享 Skill |
| `skill/mounted` | `TestMountedSkillLoadedBeforeRegistration` | `gan-e2e-<run-id>-skill-mounted-agent` | 共用云端共享 Skill |
| `skill/console_agent` | `TestConsoleAgentSkillRepeatedCalls` | `gan-e2e-<run-id>-skill-console-agent` | 共用云端共享 Skill |

另外两个真实 Skill 场景位于其他套件：

| 场景 | 测试函数 | 位置 |
| --- | --- | --- |
| `a2a/dynamic_skill` | `TestDynamicSkillMountAfterRegistration` | [`../a2a/dynamic_skill_e2e_test.go`](../a2a/dynamic_skill_e2e_test.go) |
| `a2a/agentcard` | `TestAgentCardMountedSkill` | [`../a2a-agentcard/e2e_test.go`](../a2a-agentcard/e2e_test.go) |

## 共享 Skill 复用

Go Skill 用例不再为每个 case 创建和发布新的 Skill。云端入口通过
`integration/cloud/fixtures.sh prepare` 只准备一份共享 Skill：

- 未设置 `POLARIS_SKILL_NAME` 时，创建并发布
  `gan-e2e-<run-id>-shared-skill@1.0.0`，正文包含
  `POLARIS_SKILL_MARKER=marker-<run-id>`。
- 已设置 `POLARIS_SKILL_NAME`（以及可选 `POLARIS_SKILL_VERSION`）时直接验证并
  复用外部已有 Skill，不创建也不删除。
- `fixtures.sh` 将 `POLARIS_SKILL_NAME`、`POLARIS_SKILL_VERSION` 和
  `POLARIS_SKILL_MARKER` 写入 `fixtures.env`，`run-e2e.sh` /
  `run-retained.sh` 导出给每个测试进程。
- 每个用例通过 `Config.ConnectSharedSkill` 获取已验证的 SDK 与 Skill 资源，
  只执行 `GetSkill`、`DownloadSkill`、加载和挂载，不执行创建、发布或删除。

## 五个真实 Skill 场景

### skill/published

1. 复用共享 Skill，验证 `GetSkill`/`DownloadSkill` 可读。
2. Runtime 使用 `SkillModeNames` 和共享 Skill 引用完成安装。
3. 脚本化模型先调用 `skill_load`，下一次请求包含共享 Skill 正文探针并返回
   `skill-loaded`。
4. 通过 Polaris 发现 Agent 并验证 AgentCard metadata 与 A2A 响应。

### skill/mounted

1. 创建独占 AI_AGENT 服务，通过 Console `AgentAPI.MountSkills` 在启动前挂载
   共享 Skill。
2. Runtime 使用 `SkillModeMounted`，`Prepare` 后 Repository 已包含共享 Skill。
3. `/skill-list` 返回共享 Skill 名称，`/skill <name>` 返回其发布正文。

### skill/console_agent

同一 Runtime、Repository 和 Agent 连续处理两轮 `/skill-list`、
`/skill <name>`，验证首次安装后的缓存复用和同一实例、注册端口、业务端口不变。

### a2a/dynamic_skill

`TestDynamicSkillMountAfterRegistration` 先启动无挂载的 AI_AGENT 服务，确认
`/skill-list` 返回 `No skills`；随后通过 Console 挂载共享 Skill，不重启
Runtime，周期刷新后返回名称与正文，实例 ID、host、注册端口、业务端口不变。
Go 适配器只有一个 trpc-agent-go Runtime，因此覆盖 LangGraph/AgentScope 对应的
动态挂载语义。

### a2a/agentcard

`TestAgentCardMountedSkill` 将共享 Skill 挂载到 AI_AGENT 服务，Runtime 加载后
将 Skill 写入 AgentCard；发现实例后验证 `ai-agent-card` 含该 Skill ID，并通过
A2A `/skill-list`、`/skill <name>` 返回正文。

## 生命周期与清理

- 自动创建共享 Skill 的归属状态保存在
  `integration/cloud/.logs/<run-id>/fixtures.json`，包含 `owner`、`run_id`、
  `fixture_id` 和 `activeVersion`。
- `run-e2e.sh` 普通模式退出时调用 `fixtures.sh cleanup` 删除自动创建的共享
  Skill；外部 `POLARIS_SKILL_NAME` 永不删除。
- `run-e2e.sh --retain` 与 `run-retained.sh` 保留共享 Skill fixture、进程、
  服务和实例；`integration/cloud/cleanup.sh --delete-services` 校验归属后删除。

## 运行

```bash
make -C integration build
POLARIS_SERVER=your-polaris-host \
  POLARIS_SKILL_NAME=<shared-skill-name> \
  POLARIS_SKILL_VERSION=<active-version> \
  "integration/bin/$(go env GOOS)-$(go env GOARCH)/skill.test" \
  -test.count=1 -test.v -test.timeout=10m
```

云端完整流程使用 [`../cloud/run-e2e.sh`](../cloud/run-e2e.sh)，它会自动准备或
复用共享 Skill fixture。

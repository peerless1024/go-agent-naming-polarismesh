# Polaris Go Agent / MCP 集成与云端测试说明

本文面向在云端机器上执行部署包验证的人员，说明会运行哪些测试、如何准备和执行、
如何判定通过、产物在哪里以及异常时如何清理。

打包、上传、清理选项和日志回传的完整参数见
[`README.zh_CN.md`](README.zh_CN.md)；各套件的进程、注册服务和断言细节见
各子目录的 `test.zh_CN.md`；监控指标语义、Pull/Push 步骤见
[`monitoring/README.zh_CN.md`](../monitoring/README.zh_CN.md) 与
[`monitoring/test.zh_CN.md`](../monitoring/test.zh_CN.md)。

## 测试范围与环境要求

仓库级 integration 部署包包含全部预编译测试二进制、AgentCard 示例和监控运行器，
面向 Linux x86_64（可通过 `--target` 交叉编译其他 OS/ARCH），不部署 Polaris
Server。`integration/cloud/run-e2e.sh` 默认验证以下 24 项：

- 23 个测试二进制用例（见“默认测试清单”）。
- 1 个真实监控验证运行：`run-cloud-push.sh`，默认 Push 模式、`success` 场景。

目标环境必须满足：

- Polaris 支持 AI Agent 目录查询和按类型过滤（`SERVICES + SERVICE_TYPE_AI_AGENT`），
  用于 SDK-backed 自动发现用例。
- Polaris 支持 `AI_AGENT`、`MCP_SERVER` 服务类型，以及 MCP Service Contract 的
  上报、查询、feature 读取和删除。
- Console HTTP API 可访问，用于创建/查询/删除服务和 Skill 发布、读取。
- Skill gRPC 服务可访问，用于 `skill.test` 的 Skill 数据面读取。
- 默认 Push 监控要求 Pushgateway 支持 v2 分组写入路径，并返回 HTTP 200 或 202：

```text
PUT /metrics/job/polaris-client/callee_instance_type/agent
PUT /metrics/job/polaris-client/callee_instance_type/mcp
```

- 云端主机需要 `bash`、`curl`、`jq`、`awk`、`cmp`、`ps`、`unzip` 和 `tar`，不需要
  Go 工具链；打包机需要 Go 1.21+、`jq`、`zip`、`unzip` 和 `make`。

默认连接地址：

| 组件 | 默认地址 | 用途 | 覆盖方式 |
| --- | --- | --- | --- |
| Polaris Discovery gRPC | `<polaris-host>:8091` | 注册、发现、A2A/MCP 调用与上报 | `POLARIS_GRPC_PORT` |
| Console HTTP API | `http://<polaris-host>:8090` | namespace、服务、实例、Contract、Skill 管理 | `POLARIS_HTTP_PORT` |
| Skill gRPC | `<polaris-host>:8094` | Skill 发布与数据面读取 | `POLARIS_SKILL_GRPC_PORT` |
| Pushgateway | `http://<polaris-host>:9091` | 默认 Push 监控接收 | `--pushgateway-address` 或 `POLARIS_PUSHGATEWAY_ADDRESS` |

`POLARIS_SERVER` 或 `--server` 只填写主机名或 IP，不带 scheme 和端口。

## 打包与上传

在仓库根目录构建 integration 云端包：

```bash
make -C integration package TARGET=linux/amd64

# 等价入口
./integration/cloud/build-package.sh --target=linux/amd64
```

默认输出：

```text
integration/cloud/dist/go-agent-naming-integration-<os>-<arch>-bin-<YYYYMMDD-HHMMSS>.zip
```

文件名带构建时间戳，重复构建不会覆盖旧包；解压后的顶层目录与 ZIP 同名，
同样带构建时间戳。包内包含仓库文件（排除 `.git`、
本地目录、日志、缓存和既有构建产物）、`PACKAGE-INFO.txt`、`Makefile`、测试二进制
（`a2a.test`、`a2a-auto-discovery.test`、`mcp.test`、`skill.test`、
`a2a-agentcard.test`、`a2a-v0.test`、`monitoring.test`、`harness.test`）、
示例二进制（`agentcard-provider`、`agentcard-client`）以及监控二进制
（`agent-provider`、`mcp-server`、`monitoring-caller`、`scenario-endpoints`、
`scenario-caller`、`push-relay`）。

`PACKAGE-INFO.txt` 记录 `format`、`package`、`built_at`、`git_branch`、`git_commit`、
`git_dirty`、`execution=binary`、`target`、`binary_dir`、
`monitoring_mode_default=push`、`monitoring_scenario_default=success` 以及
报告入口和自动发现运行器使用的二进制与标签。其中两个 `monitoring_*_default` 字段仅供
人工核对与排障，`run-e2e.sh` 不读取它们；实际默认值在 `run-e2e.sh` 中，
可用环境变量或命令行参数覆盖。监控二进制与其它二进制位于同一个
`binary_dir`。脚本不会写入 Token 或带凭据的地址。

上传并解压：

```bash
scp integration/cloud/dist/<package>.zip <user>@<cloud-host>:~/

# 在云端执行
unzip <package>.zip
cd <package-basename>
cat PACKAGE-INFO.txt
```

解压后的部署包内，本说明位于 `integration/cloud/test.md`。先查看入口参数：

```bash
bash integration/cloud/run-e2e.sh --help
bash integration/cloud/verify-auto-discovery.sh --help
bash integration/cloud/run-retained.sh --help
```

## 执行前检查

1. 确认当前机器可以访问 Polaris gRPC、Console HTTP API 和 Skill gRPC；使用默认
   Push 监控时还要能访问 Pushgateway。
2. 确认 `--namespace` 不是用于生产业务的 namespace，默认值为
   `go-agent-naming-e2e`。脚本会自动创建不存在的 namespace，并在结束后保留。
3. 在开启鉴权的环境中导出与服务端一致的环境变量。Token 只从环境变量读取，
   不接受命令行参数，也不会写入 `state.env`、物料包或日志正文；监控脚本只记录
   `Polaris authentication: enabled/disabled`，自动发现运行器只记录
   `auth=disabled/configured`。
4. 默认 Push 监控需要目标网关支持 v2 分组路径并返回 HTTP 200 或 202；网关开启
   写鉴权时设置 `PUSHGATEWAY_TOKEN`，中继会以 Bearer Token 转发。
5. 如使用 `--monitoring-mode=none`，仍会校验其它套件所需二进制，但不会要求
   Pushgateway 可达。

常用环境变量：

| 变量 | 作用 | 默认值 |
| --- | --- | --- |
| `POLARIS_SERVER` | 北极星主机名或 IP | 必填 |
| `POLARIS_GRPC_PORT` | Discovery gRPC 端口 | `8091` |
| `POLARIS_HTTP_PORT` | Console HTTP 端口 | `8090` |
| `POLARIS_SKILL_GRPC_PORT` | Skill gRPC 端口 | `8094` |
| `POLARIS_TOKEN` | SDK 连接与默认业务 Token | 空 |
| `POLARIS_CONSOLE_TOKEN` | Console Token，未设置时回退 `POLARIS_TOKEN` | 空 |
| `POLARIS_SKILL_TOKEN` | Skill Token，未设置时回退 `POLARIS_TOKEN` | 空 |
| `POLARIS_SERVICE_TOKEN` | 注册/心跳/反注册 Token，未设置时回退 `POLARIS_TOKEN` | 空 |
| `PUSHGATEWAY_TOKEN` | Push 中继转发到 Pushgateway 的 Bearer Token | 空 |
| `POLARIS_E2E_NAMESPACE` | 测试 namespace | `go-agent-naming-e2e` |
| `POLARIS_E2E_RUN_ID` | 运行标识，服务名和日志目录使用 | 自动生成（时间戳 + 进程号），无需手工传入 |
| `POLARIS_E2E_TIMEOUT` | 单次操作等待超时 | `30s` |
| `POLARIS_E2E_TOTAL_TIMEOUT` | 每个用例二进制的 `-test.timeout` | `20m` |
| `POLARIS_E2E_LOG_DIR` | 汇总与用例日志根目录 | `integration/cloud/.logs` |
| `POLARIS_E2E_BIN_DIR` | 预编译二进制目录 | `integration/bin/<os>-<arch>` |
| `POLARIS_E2E_ARCHIVE_DIR` | 自动日志归档输出目录 | `integration/cloud/dist` |
| `POLARIS_PUSHGATEWAY_ADDRESS` | Push 监控网关地址 | `http://<POLARIS_SERVER>:9091` |
| `POLARIS_MONITORING_MODE` | 监控模式：`push`、`pull`、`none` | `push` |
| `POLARIS_MONITORING_SCENARIO` | 监控场景：`success`、`mixed` | `success` |

## 测试入口与选择规则

### 统一入口 run-e2e.sh

```bash
# 默认执行全部套件，然后以 Push + success 执行真实监控验证
export POLARIS_SERVER=<polaris-host>
bash integration/cloud/run-e2e.sh

# Pushgateway 不在 http://<polaris-server>:9091 时指定
bash integration/cloud/run-e2e.sh --pushgateway-address=http://<pushgateway>:9091

# 监控使用 Pull 指标内容验证
bash integration/cloud/run-e2e.sh --monitoring-mode=pull

# 只跳过监控验证，套件仍全部执行
bash integration/cloud/run-e2e.sh --monitoring-mode=none

# mixed 失败与耗时场景
bash integration/cloud/run-e2e.sh --monitoring-scenario=mixed

# 保留所有测试/监控进程及远端服务、Skill 和资源，直到显式 cleanup
bash integration/cloud/run-e2e.sh --retain
```

常用选项：

| 选项 | 作用 |
| --- | --- |
| `--server=host` | 设置 `POLARIS_SERVER` |
| `--namespace=name` | 设置 `POLARIS_E2E_NAMESPACE` |
| `--run-id=id` | 可选；显式指定 `POLARIS_E2E_RUN_ID`，不传则自动生成，只允许 `[A-Za-z0-9._-]` |
| `--timeout=30s` | 设置 `POLARIS_E2E_TIMEOUT` |
| `--bin-dir=DIR` | 指定预编译二进制目录 |
| `--prepare-fixtures` / `--no-prepare-fixtures` | 自动准备或复用共享 Skill fixture（默认启用）；跳过时需预置 `POLARIS_SKILL_NAME`/`POLARIS_SKILL_VERSION` |
| `--fixture-timeout=SECONDS` | 共享 Skill 可见/发布超时，默认 `60` |
| `--retain` | 保留所有测试进程、监控进程、远端服务、Skill 和监控资源，直到 cleanup |
| `--monitoring-mode=push|pull|none` | 监控验证模式，默认 `push` |
| `--monitoring-scenario=success|mixed` | 监控场景，默认 `success` |
| `--pushgateway-address=URL` | Push 模式网关地址，必须以 `http://` 或 `https://` 开头 |
| `--no-archive` | 不自动生成日志归档；结果报告仍会生成 |
| `-v` / `--verbose` | 透传 `-test.v` 到每个用例进程 |
| `-h` / `--help` | 显示帮助 |

选择规则与校验：

- 不传监控参数时，先执行全部 8 个测试二进制中的 23 个用例，再执行真实 Push
  监控验证。
- `--retain` 为每个用例启动独立 detached 进程并等待 `KEEP` 标记，将清单写入
  `integration/cloud/.retained/<run-id>/manifest.tsv`；监控阶段以
  `--keep-processes` 启动。命令返回后不会删除任何进程、服务、Skill 或资源。
- `--monitoring-mode=pull` 时，套件结束后调用 `monitoring/run-local-pull.sh`，
  要求主调端 `/metrics` 的指标内容精确匹配场景预期。
- `--monitoring-mode=none` 时只执行测试二进制用例，不校验监控专用二进制；此时
  不校验 `--monitoring-scenario` 的取值。
- Pushgateway 地址依次取 `--pushgateway-address`、`POLARIS_PUSHGATEWAY_ADDRESS`，
  都为空时派生为 `http://<POLARIS_SERVER>:9091`。
- `--server` 为空、监控模式非法、场景非法、Pushgateway 地址不是 `http(s)://`
  或运行 ID 非法时，脚本直接以退出码 2 结束，不启动任何测试。
- 云端包中的 `PACKAGE-INFO.txt` 若记录了 `target`，运行器会核对目标平台与当前
  主机一致，不一致时退出码 2。

### 独立入口 verify-auto-discovery.sh

只验证真实 `polaris-go` `AgentDiscoveryAPI` 自动搜索用例，适合在云端单独复核：

```bash
bash integration/cloud/verify-auto-discovery.sh \
  --server=<polaris-host> \
  --namespace=go-agent-naming-e2e
```

该脚本使用 `integration,polaris_agent_discovery` 构建的
`a2a-auto-discovery.test`，注册两个真实 A2A Provider，搜索服务端目录，只调用
选中的 Provider，并验证候选失效、跳数限制和懒加载 SubAgent handoff。二进制
不存在时源码目录会自动构建；云端包缺少该二进制时直接失败。独立运行
`a2a.test` 时同一用例走测试内 raw gRPC 目录；`run-e2e.sh` 只运行
`a2a-auto-discovery.test` 中的 SDK-backed 版本，并在 `a2a.test` 中跳过它。

常用选项：`--server`、`--namespace`、`--run-id`、`--timeout`（默认 `30s`）、
`--total-timeout`（默认 `10m`）、`--grpc-port`（默认 `8091`）、`--http-port`
（默认 `8090`）、`--bin-dir`、`--no-build`、`--keep`。云端长时间保留请优先用
`run-retained.sh`，不要用 `--keep`。

### 保留进程入口 run-retained.sh

需要在断言通过后继续检查服务、Skill 或 Provider 进程时，可使用
`run-e2e.sh --retain` 或只保留指定套件：

```bash
bash integration/cloud/run-retained.sh \
  --suite=a2a,a2a-dynamic-skill,a2a-auto-discovery,mcp,skill,skill-console,a2a-agentcard,a2a-v0
```

`--suite` 支持 `a2a`、`a2a-dynamic-skill`、`a2a-auto-discovery`、`mcp`、
`skill`、`skill-mounted`、`skill-console`、`a2a-agentcard`、`agentcard-skill`、
`a2a-v0`、`agentcard-10`、`agentcard-03`、`agentcard-noserve`。`skill` 会启动
`skill`（published）、`skill-mounted`（预挂载）、`skill-console`（重复请求复用
安装缓存）；`a2a` 同时包含 `a2a-dynamic-skill`（注册后挂载并动态刷新），
`a2a-agentcard` 同时包含 `agentcard-skill`。每个选中的套件在独立分离进程中运行，
断言通过后进入 keep 模式并阻塞；run ID 自动生成，进程 manifest 保存在
`integration/cloud/.retained/<run-id>/`。该命令不会自动清理。

### 独立监控入口

监控专用包或 integration 包也可以直接调用监控运行器：

```bash
# Push 接收验证（integration 包内）
bash integration/monitoring/run-cloud-push.sh \
  --polaris-server <polaris-host> \
  --namespace go-agent-naming-e2e \
  --run-id local-push-01 \
  --pushgateway-address http://<pushgateway>:9091

# Pull 指标内容验证
bash integration/monitoring/run-local-pull.sh \
  --polaris-server <polaris-host> \
  --namespace go-agent-naming-e2e \
  --run-id local-pull-01 \
  --scenario mixed
```

监控脚本依次从 `--bin-dir`、`integration/monitoring/bin`、
`integration/bin/<os>-<arch>` 和 `integration/monitoring/.build/bin` 查找二进制。
需要保留进程或远端服务时使用 `--keep-processes` 或 `--keep-remote`，之后按
“清理与异常恢复”处理。

## 默认测试清单

`run-e2e.sh` 按以下顺序执行 23 个测试二进制用例，再执行真实监控验证：

| 顺序 | 套件 / 用例 | 验证内容 | 真实依赖 | 详细说明 |
| ---: | --- | --- | --- | --- |
| 1 | `a2a/TestA2ARegistrationDiscoveryStreamingAndCancellation` | AI_AGENT 注册、AgentCard 发现、单次调用、流式事件与取消 | Polaris、loopback A2A | [`a2a/test.zh_CN.md`](../a2a/test.zh_CN.md) |
| 2 | `a2a/TestDynamicSkillMountAfterRegistration` | 注册时无挂载 Agent，Console 挂载复用共享 Skill 后周期刷新，`/skill-list` 与 `/skill <name>` 返回正文且实例身份不变 | Polaris、Console/AgentAPI、Skill gRPC、loopback A2A | [`a2a/test.zh_CN.md`](../a2a/test.zh_CN.md) |
| 3 | `a2a-auto-discovery/TestA2AAutoDiscoverySearchInvalidationAndInvocation` | 真实 `AgentDiscoveryAPI` 目录搜索、候选失效、跳数限制、懒加载 SubAgent | Polaris（支持类型过滤目录）、loopback A2A | [`a2a/test.zh_CN.md`](../a2a/test.zh_CN.md) |
| 4 | `mcp/TestMCPMetadataContractDiscoveryAndPool` | MCP metadata、Service Contract 收集与上报、Pool 发现、`echo` 工具调用、Console feature 校验 | Polaris、loopback MCP | [`mcp/test.zh_CN.md`](../mcp/test.zh_CN.md) |
| 5 | `mcp/TestMCPContractLifecycle` | 反注册后契约保留、同版本更新、空目录保持摘要与 revision、版本隔离 | Polaris | [`mcp/test.zh_CN.md`](../mcp/test.zh_CN.md) |
| 6 | `skill/TestPublishedSkillInstallAndModelInjection` | 复用云端共享 Skill，下载安装、`skill_load` 注入模型请求、A2A 返回 `skill-loaded` | Polaris、Skill gRPC、loopback A2A、脚本化模型 | [`skill/test.zh_CN.md`](../skill/test.zh_CN.md) |
| 7 | `skill/TestMountedSkillLoadedBeforeRegistration` | 启动前通过 Console 将共享 Skill 预挂载到 Agent 服务，Runtime 从挂载加载并通过 `/skill-list`、`/skill <name>` 返回正文 | Polaris、Console/AgentAPI、Skill gRPC、loopback A2A、命令型 Agent | [`skill/test.zh_CN.md`](../skill/test.zh_CN.md) |
| 8 | `skill/TestConsoleAgentSkillRepeatedCalls` | 同一 Agent、Loader 和编译图连续处理 `/skill-list`、`/skill <name>` 两轮请求，首次安装后复用缓存且实例身份不变 | Polaris、Skill gRPC、loopback A2A、命令型 Agent | [`skill/test.zh_CN.md`](../skill/test.zh_CN.md) |
| 9 | `a2a-agentcard/TestPrebuiltAgentCardExamples-provider` | 预编译 `agentcard-provider` 存在且可执行 | 无 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 10 | `a2a-agentcard/TestPrebuiltAgentCardExamples-client` | 预编译 `agentcard-client` 存在且可执行 | 无 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 11 | `a2a-agentcard/TestExampleProcessDirUsesConfiguredRoot` | 子进程目录独立、位于配置根下且各自包含 `log/` 与 `POLARIS_E2E_CASE_ROOT` | 无 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 12 | `a2a-agentcard/TestA2AAgentCardExampleAcrossProcesses` | 3 个 Provider 子进程（Agent A、Agent B v1/v2）+ 1 个 Client 子进程，跨进程双版本调用 | Polaris、4 个子进程 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 13 | `a2a-agentcard/TestAgentCardMultiProtocolProvider-schema-10` | 1.0 AgentCard 单卡三接口：JSON-RPC 1.0、JSON-RPC 0.3、HTTP+JSON 1.0 均可调用 | Polaris、Provider 子进程 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 14 | `a2a-agentcard/TestAgentCardMultiProtocolProvider-schema-03` | 0.3 顶层字段与 `additionalInterfaces`，同一实例三接口可调用 | Polaris、Provider 子进程 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 15 | `a2a-agentcard/TestAgentCardMultiProtocolProvider-no-serve` | `-no-serve` 不监听业务端口，`ai-agent-card` 与文件字节完全一致 | Polaris、Provider 子进程 | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 16 | `a2a-agentcard/TestAgentCardMountedSkill` | 将共享 Skill 挂载到 Agent 服务，AgentCard 暴露该 Skill，A2A `/skill-list`、`/skill <name>` 返回共享正文 | Polaris、Console/AgentAPI、Skill gRPC、loopback A2A | [`a2a-agentcard/test.zh_CN.md`](../a2a-agentcard/test.zh_CN.md) |
| 17 | `a2a-v0/TestA2AV02RegistrationDiscoveryCallAndPullMonitoring` | AgentCard 0.3 + 接口协议 0.2.5 选择、`message/send` / `message/stream`、完成上报与 Pull 指标 5 组/35 样本 | Polaris、loopback A2A v0.2.5 | [`a2a-v0/test.zh_CN.md`](../a2a-v0/test.zh_CN.md) |
| 18 | `monitoring/TestPullCallMetrics` | mock Polaris + loopback fixture 下 Pull 指标精确 8 组/56 样本与七项指标值 | 无（进程内 mock 与 loopback） | [`monitoring/test.zh_CN.md`](../monitoring/test.zh_CN.md) |
| 19 | `monitoring/TestPushCallMetrics` | v2 Push 批次路径、版本/上下文/批次/完成分钟头、七项指标、Agent/MCP 隔离、v1 微服务旧路径 | 无（本地 Pushgateway 协议接收端） | [`monitoring/test.zh_CN.md`](../monitoring/test.zh_CN.md) |
| 20 | `harness/TestSharedSkillProbeText` | 共享 Skill 正文探针解析，适配自动 fixture 与外部 Skill | 无 | 源码 [`internal/harness/config_test.go`](../internal/harness/config_test.go) |
| 21 | `harness/TestConnectSharedSkillRequiresEnvironment` | 未配置共享 Skill 环境变量时明确失败 | 无 | 源码 [`internal/harness/config_test.go`](../internal/harness/config_test.go) |
| 22 | `harness/TestSkillContentFromPackage` | 从 Skill ZIP 提取 `SKILL.md` | 无 | 源码 [`internal/harness/config_test.go`](../internal/harness/config_test.go) |
| 23 | `harness/TestCaseRuntimeUsesConfiguredRoot` | 用例日志目录与 LocalCache 持久化目录隔离 | 无 | 源码 [`internal/harness/config_test.go`](../internal/harness/config_test.go) |
| 24 | 真实监控验证（默认 `push` + `success`） | 真实 Polaris 注册/发现/调用，Pushgateway 接收 Agent 与 MCP v2 批次；可选 Pull 验证指标内容 | Polaris、真实示例二进制、Pushgateway | [`monitoring/README.zh_CN.md`](../monitoring/README.zh_CN.md) |

`TestA2AAutoDiscoverySearchInvalidationAndInvocation` 在 `a2a.test` 中还有一份
使用测试内 raw gRPC 目录的实现；`run-e2e.sh` 通过 `case_specs` 跳过它，
由 `a2a-auto-discovery.test` 独占执行，避免重复运行。

## Fixture 与资源生命周期

`integration/cloud/fixtures.sh prepare` 在每轮云端运行前只准备一份共享 Skill：

- 未设置 `POLARIS_SKILL_NAME` 时，创建并发布
  `gan-e2e-<run-id>-shared-skill@1.0.0`，正文包含
  `POLARIS_SKILL_MARKER=marker-<run-id>`。
- 已设置 `POLARIS_SKILL_NAME`（以及可选 `POLARIS_SKILL_VERSION`）时复用外部
  已发布 Skill，标记为 external，不创建也不删除。
- `POLARIS_SKILL_NAME`、`POLARIS_SKILL_VERSION` 和 `POLARIS_SKILL_MARKER`
  写入 `integration/cloud/.logs/<run-id>/fixtures.env` 并导出给所有用例。
  每个 Skill 用例只执行下载、安装、加载或挂载，不再逐个创建或发布 Skill。
- 自动创建 Skill 的归属状态位于
  `integration/cloud/.logs/<run-id>/fixtures.json`，包含
  `owner`、`run_id`、`fixture_id` 与 `activeVersion`；`--retain` 时保留该
  fixture 和状态文件，直到 `cleanup.sh --delete-services` 校验归属后删除。

每个用例仍自行创建带 run ID 的独占 Agent/MCP 服务；共享 namespace 保留。服务名
格式为 `gan-e2e-<run-id>-*`：

| 套件 | 创建的服务 / Skill |
| --- | --- |
| 共享 fixture | 一份 Skill `gan-e2e-<run-id>-shared-skill@1.0.0`（外部 `POLARIS_SKILL_NAME` 时复用） |
| a2a | `gan-e2e-<run-id>-a2a`、`gan-e2e-<run-id>-a2a-dynamic-skill-agent` |
| a2a-auto-discovery | `gan-e2e-<run-id>-auto-billing`、`-auto-order`、`-auto-coordinator`（仅本地，不注册） |
| mcp | `gan-e2e-<run-id>-mcp`、`gan-e2e-<run-id>-mcp-lifecycle` 及其 MCP Contract |
| skill | `gan-e2e-<run-id>-skill-published-agent`、`-skill-mounted-agent`、`-skill-console-agent` |
| a2a-agentcard | `gan-e2e-<run-id>-agent-a`、`-agent-b`、`-agentcard-10`、`-agentcard-03`、`-agentcard-noserve`、`-agentcard-skill` |
| a2a-v0 | `gan-e2e-<run-id>-a2a-v0` |
| 真实监控 | `gan-monitor-<run-id>-agent`、`gan-monitor-<run-id>-mcp` 及该轮独占版本的 MCP Contract |

经 `run-e2e.sh` 调用监控时，`--namespace` 取 `POLARIS_E2E_NAMESPACE`（默认
`go-agent-naming-e2e`），与集成套件共用 namespace；独立运行监控脚本时默认
`go-agent-naming-examples`。

普通服务在创建时写入归属 metadata：
`examples.owner=trpc-agent-naming-polarismesh-e2e` 与
`examples.run.id=<run-id>`。共享 Skill 的 `ext` 还记录
`examples.fixture.id=<shared-skill-name>`，状态写入 `fixtures.json`。
真实监控服务带有
`examples.owner=trpc-agent-naming-polarismesh-examples` 与
`examples.monitoring_run=<owner>:<run-nonce>`，MCP Contract 版本为
`1.0.0+<run-nonce>`。

生命周期规则：

- 每个用例进程反注册自己的 Provider 实例，并删除本轮 AI_AGENT、MCP_SERVER
  服务和 MCP Contract；测试本身不创建或删除 Skill。断言失败也会执行
  `t.Cleanup`。
- `run-e2e.sh` 普通模式退出时调用 `fixtures.sh cleanup` 清理自动创建的共享
  Skill；外部 Skill 保持不变。
- `run-e2e.sh` 给每个用例独立进程和独立目录，子进程再使用该用例目录下
  `processes/` 中的唯一目录，并各自拥有 `log/` 与 `polaris/`，互不覆盖。
- 真实监控运行器在普通模式下结束时停止 Provider、Caller、Push 中继，删除本轮
  自有服务、实例与 MCP Contract；namespace 保留。自动清理失败会使该次运行
  返回非零。
- `--retain` 会让测试进程在 `t.Cleanup` 前阻塞、监控以 `--keep-processes` 运行，
  因此测试/监控进程、远端服务、实例、共享 Skill fixture 与监控资源全部保留，直到
  `cleanup.sh --delete-services` 停止进程并按归属校验删除。强制终止或清理失败
  可能留下资源，需要按“清理与异常恢复”人工处理。

## 云端统一执行流程

`integration/cloud/run-e2e.sh` 的实际执行顺序：

1. 解析参数，校验 `POLARIS_SERVER`、监控模式、监控场景、Pushgateway 地址格式
   和（可选）运行 ID；未指定时自动生成运行 ID，非法参数以退出码 2 结束。
2. 创建 `integration/cloud/.logs/<run-id>/` 与汇总日志
   `integration/cloud/.logs/<run-id>.log`。若解压包中存在 `PACKAGE-INFO.txt`，核对
   `target` 与当前主机 OS/ARCH 一致。
3. 解析二进制目录：优先 `--bin-dir`，其次 `POLARIS_E2E_BIN_DIR`，否则
   `integration/bin/<os>-<arch>`。校验 8 个测试二进制、`agentcard-provider`、
   `agentcard-client`；监控模式非 `none` 时再校验 `agent-provider`、
   `mcp-server`、`monitoring-caller`，`mixed` 追加 `scenario-endpoints`、
   `scenario-caller`，`push` 追加 `push-relay`。缺失时退出码 2。
4. 默认调用 `integration/cloud/fixtures.sh prepare`，创建或复用一份共享
   Skill，并将 `POLARIS_SKILL_NAME`、`POLARIS_SKILL_VERSION`、
   `POLARIS_SKILL_MARKER` 导出给测试子进程；`--no-prepare-fixtures` 时要求
   环境已提供名称与版本。
5. 按固定顺序遍历测试二进制：`a2a.test`、`a2a-auto-discovery.test`、
   `mcp.test`、`skill.test`、`a2a-agentcard.test`、`a2a-v0.test`、
   `monitoring.test`、`harness.test`。每个二进制先以 `-test.list '^Test'`
   枚举测试，再按 `case_specs` 映射为独立 case。
6. 每个 case 在 `integration/cloud/.logs/<run-id>/<suite>/<case_id>/` 中启动独立进程，
   设置 `POLARIS_E2E_PROCESS_ROOT=<work_dir>/processes` 与
   `POLARIS_E2E_CASE_ROOT=<work_dir>`，传入 `-test.count=1`、
   `-test.timeout=${POLARIS_E2E_TOTAL_TIMEOUT:-20m}` 和 `-test.run=<pattern>`；
   任一 case 失败会置总状态为失败，但继续执行其余 case。传入 `--retain` 时，
   每个 case 以 `POLARIS_E2E_KEEP=1`、`-test.timeout=0` 启动 detached 进程，
   等待 `KEEP` ready 文件后将身份写入
   `integration/cloud/.retained/<run-id>/manifest.tsv`，然后继续下一个 case。
7. 校验 SDK-backed 自动发现 case 确实运行过；若未运行按失败处理。
8. 若监控模式不是 `none`，按模式调用
   `integration/monitoring/run-cloud-push.sh`（`push`，默认）或
   `integration/monitoring/run-local-pull.sh`（`pull`），传入
   `--polaris-server`、`--polaris-grpc-port`、`--polaris-http-port`、
   `--namespace`、`--run-id`、`--scenario`、`--bin-dir`、`--log-dir`，Push 模式
   追加 `--pushgateway-address`；`--retain` 时追加 `--keep-processes`。监控日志位于
   `integration/cloud/.logs/<run-id>-push/` 或 `<run-id>-pull/`，并写入
   `monitoring/result.json`、`monitoring/summary.json`，记录通过状态、
   `metrics_verified`、series 和 samples。
9. 每个用例结束（或 retained 用例到达/未到达 `KEEP` 标记）时写入
   `<suite>/<case>/result.json`，记录状态、退出码、是否 retained、耗时和日志
   相对路径；列表失败、无用例或 SDK-backed 自动发现未运行也会写入失败记录。
10. 退出时普通模式调用 `fixtures.sh cleanup` 删除自动创建的共享 Skill；
    `--retain` 保留 fixture 与状态文件。随后写入
    `integration/cloud/.logs/<run-id>/manifest.json`，调用
    `summarize-results.sh --collect` 生成 `summary.json` 和 `analysis.txt`，并在
    终端打印完整报告。报告包含开始/结束时间、退出码、passed/failed 总数、
    每个用例状态和退出码、监控指标验证结果及 series/samples。
11. 默认在报告生成后调用 `pack-logs.sh` 生成
    `integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz` 与同名
    `.sha256`；`--no-archive` 可关闭该步骤。所有套件和监控都成功且报告/归档
    步骤成功时退出码为 0；任一阶段失败退出码非零。汇总日志写入
    `integration/cloud/.logs/<run-id>.log`。

注意：`run-e2e.sh` 只执行部署包中已存在的二进制，不会在云端调用 `go test`
或 `go build`；`verify-auto-discovery.sh` 在源码目录且二进制缺失时会自动构建，
云端包缺少该二进制时直接报错。

## 云端 Push 监控验证

默认监控模式为 Push，默认场景为 `success`。该验证不需要 LLM API，调用由
确定性示例 Agent、MCP Server 和 monitoring caller 完成。

### 执行步骤

1. 运行器在 `integration/cloud/.logs/<run-id>-push/` 创建本轮目录，写入 `run.log`、
   `state.env`、`processes.tsv` 和 `monitoring-push.yaml`。
2. 通过 Console HTTP API 确认 namespace 存在，并创建带本轮归属 metadata 的
   `gan-monitor-<run-id>-agent` 与 `gan-monitor-<run-id>-mcp`。
3. 启动本机回环 Push 中继 `push-relay`（只监听 `127.0.0.1:<随机端口>`），把中继
   地址写入 `push-relay.address` 并配置为 caller 的 Push 目标。
4. 启动真实示例 Provider：
   - Agent：`agent-provider`，以 `agent-b` 角色注册 AI_AGENT 实例（注册端口 `1`，
     业务端口动态分配）。
   - MCP：`mcp-server`，注册带真实监听端口的 `MCP_SERVER` 实例，并上报本轮版本
     MCP Service Contract。
5. 等待两个服务各出现一个健康实例，并校验 MCP Service Contract 的 feature：
   - `success` 场景要求 `get_weather` 和 `add`。
   - `mixed` 场景要求 `search` 和 `lookup`。
6. 启动 Caller。Caller 在真实 SDK Context 中启用 `reportVersion: 2` 的 Push
   reporter，通过真实 A2A Resolver、MCP Pool 和 Polaris 发现完成调用后退出。
7. SDK 将批次推送到本机中继。中继只接受 v2 分组路径
   `/metrics/job/polaris-client/callee_instance_type/{agent|mcp}`，校验版本、SDK
   Context ID、Batch ID 与完成分钟后转发给目标 Pushgateway；`PUSHGATEWAY_TOKEN`
   非空时附加 `Authorization: Bearer <token>`。旧版 v1
   `/metrics/job/polaris-client/instance/...` 路径由中继直接返回 HTTP 202，不转发
   也不记录。
8. Pushgateway 返回 HTTP 200 或 202 即视为接收成功。若网关响应带
   `X-Polaris-Metrics-Accepted-Batch-ID`，中继要求其与请求 Batch ID 一致，否则
   返回 502；中继不跟随网关重定向。每个被接受的批次写入 `push-receipts/`，
   并分别更新 `push-agent.accepted.json` 与 `push-mcp.accepted.json`。
9. 运行器轮询两个接收标记，直到两者都满足：`callee_instance_type` 分别为
   `agent`/`mcp`、`gateway_status` 为 200 或 202、`sdk_context_id` 与 `batch_id`
   非空、`completed_minute > 0` 且为 60 的整数倍。
10. 普通模式结束后停止 Caller、Provider 与中继，删除本轮创建的 MCP Contract、实例和
    两个服务，并归档本轮目录；`--retain`/`--keep-processes` 时保留这些进程、
    两个服务与 MCP Contract，直到 `cleanup.sh --delete-services`。

### 场景与预期

| 场景 | A2A 调用 | MCP `tools/call` 调用 | 真实 Pull 预期 | 云端 Push 通过条件 |
| --- | --- | --- | --- | --- |
| `success`（默认） | `SendMessage` 成功 1 次；`SendStreamingMessage` 成功 1 次 | `get_weather` 成功 1 次；`add` 成功 1 次 | 4 组序列 / 28 个样本 | Agent 与 MCP 两个接收标记均有效 |
| `mixed` | `SendMessage` 成功 2 次（快/慢）、HTTP 403 1 次、HTTP 503 1 次；`SendStreamingMessage` 成功 1 次 | `search` 成功 2 次（快/慢）、HTTP 403 1 次、HTTP 503 1 次；`lookup` HTTP 200 但 `isError=true` 1 次 | 8 组序列 / 56 个样本 | Agent 与 MCP 两个接收标记均有效 |

说明：

- 云端 Push 模式只验证 Pushgateway 是否接受本次运行的 Agent 和 MCP v2 批次，
  不解析正文；持久化、Barad 接入、跨副本去重、留存和完成分钟聚合属于网关侧
  独立验证。
- Push 指标正文的精确校验由 `monitoring.test` 中的 `TestPushCallMetrics` 完成：
  校验两条 v2 分组路径、`X-Polaris-Metrics-Version=2`、
  `X-Polaris-Metrics-SDK-Context-ID`、非空 Batch ID、
  `X-Polaris-Metrics-Completed-Minute`、`text/plain; version=0.0.4`、
  七项指标值、`callee_tool` 标签、Agent/MCP 隔离，以及微服务旧版 v1 路径。
- `TestPushCallMetrics` 还会断言 Push 正文不包含 `callee_instance_type` 和
  `metric_name` 标签。
- 旧版 v1 `/metrics/job/polaris-client/instance/...` 请求在本地 `TestPushCallMetrics`
  的 mock 接收端返回 HTTP 202 并单独校验，不参与 v2 指标断言；真实 Push 运行中
  由中继直接返回 HTTP 202 且不转发。

### 常用命令

```bash
# 默认 Push + success（集成在 run-e2e.sh 中）
bash integration/cloud/run-e2e.sh

# Push + mixed
bash integration/cloud/run-e2e.sh --monitoring-scenario=mixed

# 只运行 Push 监控
bash integration/monitoring/run-cloud-push.sh \
  --polaris-server <polaris-host> \
  --pushgateway-address http://<pushgateway>:9091 \
  --scenario mixed
```

## Pull 监控验证（可选）

`--monitoring-mode=pull` 时套件结束后调用 `run-local-pull.sh`，使用真实 Polaris
和真实示例二进制，验证主调端 `GET http://127.0.0.1:<metrics-port>/metrics` 的
指标内容。Pull 不依赖 Pushgateway。

执行步骤：

1. 创建本轮独占的 Agent/MCP 服务与 MCP Contract，启动真实 Provider 和 Caller；
2. Caller 使用 `reportVersion: 2` 的 Pull reporter，默认监听
   `127.0.0.1:28081`，默认抓取间隔 `15s`；
3. 运行器在调用期间轮询 `/metrics`，用响应头 `X-Polaris-Metrics-Window-ID` 区分
   窗口，合并本轮覆盖的全部窗口后校验指标；
4. 校验 `upstream_rq_total`、`upstream_rq_success`、`upstream_rq_4xx`、
   `upstream_rq_5xx`、`upstream_rq_timeout`（总耗时）、`upstream_rq_max_timeout`、
   `upstream_rq_min_timeout` 七项指标，以及 namespace、服务、实例、实例类型、
   方法、Tool、结果和结果码标签；
5. 发现、MCP 初始化、`tools/list` 不产生调用样本；4xx/5xx 只按实际 HTTP 状态
   分类，HTTP 200 且 `isError=true` 的 MCP Tool 结果不计入 success/4xx/5xx；
6. 多调用成功组必须满足 `sum > max > min` 且 `sum >= max + min`；单调用组
   `sum == max == min`。耗时比较允许 1 纳秒（`0.000001` 毫秒）误差。

Pull 通过标准：

| 场景 | 序列数 | 样本数 | 备注 |
| --- | ---: | ---: | --- |
| `success` | 4 | 28 | Agent `SendMessage`、`SendStreamingMessage`；MCP `get_weather`、`add` |
| `mixed` | 8 | 56 | 另含 Agent 403、MCP 403/503/Tool Error 及快慢耗时组 |

`a2a-v0.test` 自身也包含 Pull 指标断言：5 组序列、35 个样本，精确比较 total、
success、4xx、5xx、总耗时、最大耗时和最小耗时。

## 结果、判定标准与产物

### run-e2e 目录结构

```text
integration/cloud/.logs/
├── <run-id>.log                         # 汇总日志
├── <run-id>/
│   ├── manifest.json                    # 运行元数据、起止时间、退出码、fixture 状态
│   ├── summary.json                     # 聚合 passed/failed、逐用例结果与监控指标
│   ├── analysis.txt                     # 终端打印的完整可读报告
│   ├── fixtures.json                    # 共享 Skill 归属状态
│   ├── fixtures.env                     # POLARIS_SKILL_* 导出值
│   ├── fixtures-prepare.log
│   ├── fixtures-cleanup.log
│   ├── <suite>/<case>/result.json       # 单用例状态、退出码、retained、耗时、日志路径
│   ├── a2a/<case>/log/<case>.log
│   ├── a2a/<case>/processes/
│   ├── a2a-auto-discovery/<case>/...
│   ├── mcp/<case>/...
│   ├── skill/<case>/...
│   ├── a2a-agentcard/<case>/...
│   ├── a2a-v0/<case>/...
│   ├── monitoring/result.json           # 监控阶段结果行
│   ├── monitoring/summary.json          # metrics_verified / series / samples
│   └── harness/<case>/...
├── <run-id>-push/                       # 默认 Push 真实监控（或 -pull）
│   ├── run.log
│   ├── state.env
│   ├── processes.tsv
│   ├── monitoring-push.yaml
│   ├── agent-provider.log
│   ├── mcp-server.log
│   ├── monitoring-caller.log
│   ├── push-relay.address
│   ├── push-relay.log
│   ├── push-receipts/
│   ├── push-agent.accepted.json
│   ├── push-mcp.accepted.json
│   ├── push.acceptance.log
│   ├── <service>.instances.json
│   └── <mcp-service>.contracts.json / .features.json
└── <run-id>-pull/                       # Pull 模式额外产物
    ├── pull.metrics
    ├── pull.snapshot
    ├── pull.headers
    ├── pull.window-ids
    ├── pull.windows/
    └── pull.verify.log
```

每个用例目录下的 `log/` 保存该进程 stdout/stderr 与 Polaris SDK 日志，`polaris/`
（位于用例目录或子进程目录）保存持久化的 LocalCache 数据。监控运行目录中还有
`monitoring-caller.log` / `scenario-caller.log`、`scenario-endpoints.log` 等按
场景变化的进程日志。

### 判定标准

- `run-e2e.sh` 返回退出码 0，`manifest.json` 的 `exit_code` 为 0，且
  `summary.json` 中 `failed` 为 0、没有 `missing_results`。
- `analysis.txt` 中每个选中的测试二进制用例都有 `passed` 行；失败用例记录
  非零 `code`，retained 用例在到达 `KEEP` 标记后记录 `retained=true`。
- `integration/cloud/.logs/<run-id>.log` 中每个
  `[verify] suite=... case=...` 对应的进程均无失败输出。
- 每个选中的测试二进制用例进程退出码为 0；`-test.count=1` 下无重复执行。
- 默认 Push 监控：`push-agent.accepted.json` 与 `push-mcp.accepted.json` 均存在
  且字段校验通过（见“云端 Push 监控验证”第 9 步）。
- Pull 监控：合并后的 `pull.metrics` 精确匹配所选场景的序列数、样本数和七项
  指标值。
- 使用 `--monitoring-mode=none` 时，只要求 23 个测试二进制用例全部通过。

### 建议排查顺序

1. `analysis.txt` 先看总数、失败用例和退出码；再看 `summary.json` 的逐用例
   状态和 `manifest.json` 的起止时间/fixture/归档信息。
2. 进入对应用例目录查看 `result.json`、`log/<case>.log` → 子进程
   `processes/*/log/*.log` →
   `polaris/backup/`。
3. `integration/cloud/.logs/<run-id>.log` 查找首个 `[verify] FAIL` 或非零退出用例。
4. 监控 Push：`<run-id>-push/run.log` → `push.acceptance.log` →
   `push-relay.log` → `push-agent.accepted.json` / `push-mcp.accepted.json` →
   `push-receipts/` → Provider、MCP、Caller 日志。
5. 监控 Pull：`<run-id>-pull/run.log` → `pull.verify.log` → `pull.headers` →
   `pull.metrics` → `pull.windows/` → Provider、MCP、Caller 日志。
6. 资源与清理：`state.env`、`processes.tsv`、服务实例/Contract 响应；异常时再
   结合 `cleanup.sh` 与 monitoring `cleanup.sh` 的 dry-run 输出。

### 日志回传

`run-e2e.sh` 默认会自动打包日志并生成 `.sha256`，排除敏感文件（retained env、
`.cloud-state`、`.DS_Store`）；传入 `--no-archive` 可关闭。也可以手动重新打包：

```bash
bash integration/cloud/pack-logs.sh --run-id cloud-verify-01
```

默认输出 `integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz`，包含
`integration/cloud/.retained/<run-id>/`、`integration/cloud/.logs/<run-id>.log`、
`integration/cloud/.logs/<run-id>*/`（包括 `manifest.json`、`summary.json`、
`analysis.txt` 和逐用例 `result.json`）以及可选的 `--source` 目录；同时写出
`<archive>.sha256`，可按终端打印的 `verify` 命令校验。

## 清理与异常恢复

### 正常运行后的边界

- 普通集成用例在 `t.Cleanup` 中反注册实例并删除自己的服务与 MCP Contract；
  共享 Skill fixture 由 `run-e2e.sh` 退出时按归属清理，共享 namespace 保留。
- `--retain` 运行期间测试进程阻塞在 `KEEP`、监控使用 `--keep-processes`，进程、
  服务、实例、共享 Skill fixture 与监控资源全部保留；由 cleanup 显式清理。
- 真实监控运行器自动停止本轮进程并删除 `gan-monitor-<run-id>-agent`、
  `gan-monitor-<run-id>-mcp` 及独占版本的 MCP Contract；namespace 保留。
- `integration/cloud/.logs/`、`integration/cloud/.retained/`、`integration/cloud/dist/` 和解压后的
  部署包目录不会自动删除。

### 普通集成资源清理

正常测试会自动清理服务，共享 Skill 由 `run-e2e.sh` 自动清理。使用
`run-e2e.sh --retain`、`run-retained.sh`，或运行
被强制中断而留下资源时，使用 `integration/cloud/cleanup.sh`。带
`--delete-services` 且不传 `--run-id` 时，会扫描 `integration/cloud/.logs` 与
`integration/cloud/.retained` 下的所有记录；传 `--run-id` 时只处理该次运行：

```bash
# 先预览所有已记录运行
bash integration/cloud/cleanup.sh \
  --delete-services \
  --dry-run \
  --polaris-server "$POLARIS_SERVER"

# 确认后执行
bash integration/cloud/cleanup.sh \
  --delete-services \
  --force \
  --polaris-server "$POLARIS_SERVER"

# 只处理指定 run ID
bash integration/cloud/cleanup.sh \
  --run-id <run-id> \
  --delete-services \
  --dry-run \
  --polaris-server "$POLARIS_SERVER"

bash integration/cloud/cleanup.sh \
  --run-id <run-id> \
  --delete-services \
  --force \
  --polaris-server "$POLARIS_SERVER"
```

该脚本会停止 manifest 中身份仍匹配的测试进程，调用监控 cleanup 停止监控进程
并删除监控服务与 Contract，扫描 `fixtures.json` 清理共享 Skill，核对
远端 Skill 的 `owner`、`run_id`、`fixture_id` 与 `activeVersion` 后再删除，
最后按 run ID 删除 `gan-e2e-<run-id>-*` 服务和对应 Skill。任何归属不匹配都会
拒绝删除并返回非零。

仅停止 retained 进程、不访问 Console 时：

```bash
bash integration/cloud/cleanup.sh --run-id inspect-01 --stop-processes
```

`--stop-processes` 不能与 `--delete-services` 或 `--dry-run` 组合。retained 测试
进程收到 SIGTERM 后会执行正常的 `t.Cleanup`，通常会在优雅停止过程中删除本轮
服务和实例。

### 监控资源清理

`integration/cloud/cleanup.sh --delete-services` 会按运行目录自动调用监控 cleanup，
停止进程并删除 `gan-monitor-*` 服务与 Contract。只运行独立监控包或需要单独
清理监控运行时，也可以直接调用监控脚本：

```bash
# run-e2e.sh 调用后的运行目录位于 integration/cloud/.logs/<run-id>-push 或 -pull
bash integration/monitoring/cleanup.sh \
  --log-dir "$PWD/integration/cloud/.logs" \
  --run-id <run-id>-push \
  --dry-run

bash integration/monitoring/cleanup.sh \
  --log-dir "$PWD/integration/cloud/.logs" \
  --run-id <run-id>-push
```

监控专用包中直接使用 `./cleanup.sh --latest --dry-run` /
`./cleanup.sh --latest`。清理前会重新核对 `state.env` 中的归属记录，只停止本轮
记录的进程并删除本轮归属的服务与 Contract；可用 `--keep-remote` 仅停进程保留
服务。

### 日志与运行目录

确认日志已回传并校验、远端资源已按要求清理后，可按具体运行目录删除：

```bash
rm -rf integration/cloud/.logs/<run-id> integration/cloud/.logs/<run-id>-push
rm -f integration/cloud/.logs/<run-id>.log
rm -f integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz
```

删除前确认目录名和归属，避免影响其他运行记录。retained 目录
`integration/cloud/.retained/<run-id>/` 需在停止进程并确认不再需要现场后自行删除。

## 相关文档

- [integration README（中文）](README.zh_CN.md)
- [integration README（English）](README.md)
- [监控验证说明（中文）](../monitoring/README.zh_CN.md)
- [监控自动化测试说明](../monitoring/test.zh_CN.md)
- [a2a 用例说明](../a2a/test.zh_CN.md)
- [mcp 用例说明](../mcp/test.zh_CN.md)
- [skill 用例说明](../skill/test.zh_CN.md)
- [a2a-agentcard 用例说明](../a2a-agentcard/test.zh_CN.md)
- [a2a-v0 用例说明](../a2a-v0/test.zh_CN.md)

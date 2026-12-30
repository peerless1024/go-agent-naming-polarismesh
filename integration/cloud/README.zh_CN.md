[English](README.md) | 中文

# 集成测试

远端 AI Registry 套件通过 `integration` build tag 与普通
`go test ./...` 隔离。监控套件走本地回环，包含在默认测试中，不依赖远端北极星。

| 套件 | 真实依赖 | 断言 |
| --- | --- | --- |
| [a2a](../a2a) | 北极星、loopback A2A | AgentCard metadata、发现、单次调用、流式输出、取消、动态 Agent 搜索与调用 |
| [a2a 真实目录](#真实-agent-自动搜索) | 支持类型过滤的北极星 Agent 目录、loopback A2A | `polaris-go` `AgentDiscoveryAPI`、选中 Agent 调用、候选失效、跳数限制、懒加载 SubAgent handoff |
| [mcp](../mcp) | 北极星、loopback MCP | MCP metadata、Service Contract、发现、Pool 工具调用 |
| [skill](../skill) | 北极星 Skill 数据面、loopback A2A | `skill/published`、`skill/mounted`、`skill/console_agent`；所有用例复用云端准备的一份共享 Skill，通过 `/skill-list`、`/skill <name>` 验证 |
| [a2a-agentcard](../a2a-agentcard) | 北极星、loopback A2A | 已注册 Agent A 调用两个版本的 Agent B；Provider 默认模式验证北极星 AI 注册中心的 AgentCard 1.0/0.3 多协议增强 |
| [a2a-v0](../a2a-v0) | 北极星、loopback A2A v0.2.5 | AgentCard 0.2.5 接口选择、v0 `message/send` / `message/stream`、完成上报和 Pull 指标准确性 |
| [monitoring](../monitoring) | 仅回环测试服务 | A2A、MCP 的 Pull 数值准确性和 Push 推送成功 |

## 用例文档

每个套件都说明拉起的进程、注册的服务、调用关系和验证方式：

- [test.md](./test.md)（云端部署、全部用例清单与通过标准）
- [a2a/test.zh_CN.md](../a2a/test.zh_CN.md)
- [mcp/test.zh_CN.md](../mcp/test.zh_CN.md)
- [skill/test.zh_CN.md](../skill/test.zh_CN.md)
- [a2a-agentcard/test.zh_CN.md](../a2a-agentcard/test.zh_CN.md)
- [a2a-v0/test.zh_CN.md](../a2a-v0/test.zh_CN.md)
- [monitoring/test.zh_CN.md](../monitoring/test.zh_CN.md)

`a2a`、`a2a-v0`、`a2a-agentcard` 和 `skill` 使用确定性或脚本化模型，不需要外部
LLM；`mcp` 直接通过适配层 Pool 调用 MCP 工具。因此整套测试不需要 LLM API key。

## 前置条件

- 编译和打包测试的机器需要 Go 1.21 或更新版本。
- 远端套件需要可访问的北极星环境。
- Discovery gRPC、Console HTTP 和 Skill gRPC 均可用。
- 允许在非 `default` namespace 创建服务、实例和 Skill。
- 真实 Agent 自动搜索运行器要求服务端支持
  `SERVICES + SERVICE_TYPE_AI_AGENT`。

环境变量：

| 变量 | 用途 | 默认值 |
| --- | --- | --- |
| `POLARIS_SERVER` | 北极星地址 | 必填 |
| `POLARIS_GRPC_PORT` | Discovery gRPC 端口 | `8091` |
| `POLARIS_HTTP_PORT` | Console HTTP 端口 | `8090` |
| `POLARIS_SKILL_GRPC_PORT` | Skill gRPC 端口 | `8094` |
| `POLARIS_TOKEN` | Discovery token | 空 |
| `POLARIS_CONSOLE_TOKEN` | Console token | 回退到 `POLARIS_TOKEN` |
| `POLARIS_SKILL_TOKEN` | Skill token | 回退到 `POLARIS_TOKEN` |
| `POLARIS_SERVICE_TOKEN` | 注册 token | 回退到 `POLARIS_TOKEN` |
| `POLARIS_E2E_NAMESPACE` | 测试 namespace | `go-agent-naming-e2e` |
| `POLARIS_E2E_RUN_ID` | 运行标识 | 自动生成（时间戳 + 进程号），无需手工传入 |
| `POLARIS_E2E_TIMEOUT` | 单次操作超时 | `30s` |
| `POLARIS_E2E_ARCHIVE_DIR` | 自动日志归档输出目录 | `integration/cloud/dist` |
| `POLARIS_PUSHGATEWAY_ADDRESS` | Push 监控的 Pushgateway 地址 | `http://<POLARIS_SERVER>:9091` |
| `PUSHGATEWAY_TOKEN` | 可选的 Pushgateway Bearer Token | 空 |
| `POLARIS_MONITORING_MODE` | 监控验证模式：`push`、`pull` 或 `none` | `push` |
| `POLARIS_MONITORING_SCENARIO` | 监控场景：`success` 或 `mixed` | `success` |

北极星鉴权默认关闭，这类部署无需设置任何 token。只有目标服务端开启鉴权
时才设置 `POLARIS_TOKEN`。`POLARIS_CONSOLE_TOKEN` 和
`POLARIS_SERVICE_TOKEN` 是可选覆盖项，未设置时回退到 `POLARIS_TOKEN`。

## 运行

没有外部服务时也可单独验证监控：

```bash
go test -race -count=1 -v ./integration/monitoring
```

运行前先构建全部 integration 套件、AgentCard example 和监控二进制：

```bash
make -C integration build
```

产物位于 `integration/bin/<os>-<arch>/`。`run-e2e.sh` 和 `run-retained.sh`
只执行这些二进制，不会再调用 `go test` 或 `go build`。
`verify-auto-discovery.sh` 在专用二进制不存在时会自动构建；独立的监控运行脚本
在源码目录找不到打包二进制时也会用 Go 构建。云端压缩包已经包含这些二进制，
不需要 Go。

```bash
export POLARIS_SERVER=your-polaris-host
bash integration/cloud/run-e2e.sh
```

`run-e2e.sh` 先运行 integration 套件，再执行真实监控验证。监控默认使用
Push 模式并默认推送到 `http://$POLARIS_SERVER:9091`；可以用
`--pushgateway-address`/`POLARIS_PUSHGATEWAY_ADDRESS` 覆盖地址，用
`--monitoring-mode=pull` 改为 Pull，或用 `--monitoring-mode=none` 跳过监控。

只跑一个套件：

```bash
make -C integration build
POLARIS_SERVER=your-polaris-host \
  "integration/bin/$(go env GOOS)-$(go env GOARCH)/a2a.test" \
  -test.count=1 -test.v -test.timeout=10m
```

直接运行测试二进制时，每个 case 使用临时运行目录，测试结束后 SDK 日志和缓存
会随目录删除。需要保留或打包每个 case 的 `log/` 和 `polaris/` 时，使用
`run-e2e.sh` 或 `run-retained.sh`。

### 真实 Agent 自动搜索

`a2a.test` 使用测试内的原始 gRPC 目录，使既有 A2A 套件可以独立验证服务端
协议。需要验证 `go.mod` 中真实 `polaris-go` `AgentDiscoveryAPI` 时，使用
专用运行器：

```bash
bash integration/cloud/verify-auto-discovery.sh \
  --server=your-polaris-host \
  --namespace=go-agent-naming-e2e
```

二进制不存在时，运行器会使用 `integration,polaris_agent_discovery` 构建
`a2a-auto-discovery.test`。它注册两个真实 AI_AGENT Provider，搜索服务端
目录，只调用选中的 Provider，并验证候选失效、跳数限制和懒加载 SubAgent
handoff。整套验证不使用 LLM。

本地服务端使用非默认端口时，可以传 `--grpc-port` 和 `--http-port`：

```bash
bash integration/cloud/verify-auto-discovery.sh \
  --server=127.0.0.1 --grpc-port=18091 --http-port=18090
```

服务端开启鉴权时，在同一命令前导出 `POLARIS_TOKEN`。只有 Console 和注册
使用不同凭证时，才需要设置 `POLARIS_CONSOLE_TOKEN` 和
`POLARIS_SERVICE_TOKEN`。运行器只记录 `auth=disabled` 或
`auth=configured`，不会输出 token 值。

汇总日志写入 `integration/cloud/.logs/<run-id>-auto-discovery.log`。测试进程在
`integration/cloud/.logs/<run-id>-auto-discovery-run/` 中运行，其中 `log/` 保存该
进程的 stdout/stderr 和 Polaris SDK 日志，`polaris/` 保存已持久化的
LocalCache 数据。服务端未实现类型过滤 Agent 目录时会明确返回
`ErrCodeAgentDiscoveryUnsupported`，运行器不会回退到原始目录或静态 Agent。

没有服务端时只构建：

```bash
make -C integration build
```

`run-e2e.sh` 支持：

| 参数 | 作用 |
| --- | --- |
| `--server=host` | 设置 `POLARIS_SERVER` |
| `--namespace=name` | 设置 `POLARIS_E2E_NAMESPACE` |
| `--run-id=id` | 可选；显式指定 run ID，不传则自动生成 |
| `--timeout=30s` | 设置单次操作超时 |
| `--bin-dir=DIR` | 指定预编译二进制目录 |
| `--prepare-fixtures` / `--no-prepare-fixtures` | 自动准备或复用共享 Skill fixture（默认启用）；跳过时需预置 `POLARIS_SKILL_NAME`/`POLARIS_SKILL_VERSION` |
| `--fixture-timeout=SECONDS` | 等待共享 Skill 可见/发布的超时，默认 `60` |
| `--retain` | 保留全部测试进程、监控进程及远端服务、Skill 和监控资源，直到执行 cleanup |
| `--monitoring-mode=push|pull|none` | 监控验证模式，默认 `push` |
| `--monitoring-scenario=success|mixed` | 监控场景，默认 `success` |
| `--pushgateway-address=URL` | Push 模式的 Pushgateway 地址，默认取 `POLARIS_PUSHGATEWAY_ADDRESS` 或 `http://<server>:9091` |
| `--no-archive` | 不自动生成日志归档；结果报告仍会生成 |
| `-v` | 输出详细测试日志 |

## 云上部署包

仓库只提供打包步骤；上传、部署、执行和清理由云测试流程负责。

```bash
# 构建并打包全部云端测试：
make -C integration package TARGET=linux/amd64

# 等价的直接脚本：
./integration/cloud/build-package.sh --target=linux/amd64
```

二进制包输出为
`integration/cloud/dist/go-agent-naming-integration-linux-amd64-bin-<YYYYMMDD-HHMMSS>.zip`
（例如 `go-agent-naming-integration-linux-amd64-bin-20261222-114300.zip`），
文件名带构建时间戳，重复打包不会覆盖旧包；解压后的顶层目录与 ZIP 同名
（同样带构建时间戳）。包内包含全部 integration test
可执行文件、监控二进制（`agent-provider`、`mcp-server`、`monitoring-caller`、
`scenario-endpoints`、`scenario-caller`、`push-relay`）以及 AgentCard
provider/client，因此云端不需要安装 Go。目标 OS/CPU 架构必须与云端一致；
二进制使用 `CGO_ENABLED=0` 静态编译。

压缩包包含 integration 目录、`PACKAGE-INFO.txt`、`Makefile`，以及：

- `integration/cloud/run-e2e.sh`
- `integration/cloud/verify-auto-discovery.sh`
- `integration/cloud/run-retained.sh`
- `integration/cloud/cleanup.sh`
- `integration/cloud/pack-logs.sh`
- `integration/cloud/fixtures.sh`
- `integration/cloud/summarize-results.sh`
- `integration/cloud/lib.sh`

压缩包同时包含使用 `integration,polaris_agent_discovery` 和 `go.mod`
固定 `polaris-go` 提交编译的 `a2a-auto-discovery.test`。

`integration/cloud/run-e2e.sh` 会先运行套件，再执行真实监控验证，默认使用 Push；
传 `--monitoring-mode=pull` 改为 Pull，传 `--monitoring-mode=none` 跳过监控。
Push 地址依次取 `--pushgateway-address`、`POLARIS_PUSHGATEWAY_ADDRESS`，最后
回退到 `http://<POLARIS_SERVER>:9091`。

云测试机需要 `bash`、`curl`、`jq` 和 `unzip`，并能访问目标北极星；不需要
安装 Go。

### 共享 Skill Fixture

`integration/cloud/run-e2e.sh` 在运行测试前调用
`integration/cloud/fixtures.sh prepare`，只创建并发布一份共享 Skill：

- 未设置 `POLARIS_SKILL_NAME` 时，默认创建
  `gan-e2e-<run-id>-shared-skill@1.0.0`，正文包含
  `POLARIS_SKILL_MARKER=marker-<run-id>`。
- 已设置 `POLARIS_SKILL_NAME`（以及可选的 `POLARIS_SKILL_VERSION`）时，
  验证并复用外部已有 Skill，不创建也不删除。
- `fixtures.sh` 把 `POLARIS_SKILL_NAME`、`POLARIS_SKILL_VERSION` 和
  `POLARIS_SKILL_MARKER` 写入 `integration/cloud/.logs/<run-id>/fixtures.env`，
  `run-e2e.sh` 将其导出给所有测试进程；每个 Skill 用例只下载、加载或挂载该
  共享 Skill，不再逐个创建或发布 Skill。
- 自动创建的共享 Skill 归属状态记录在
  `integration/cloud/.logs/<run-id>/fixtures.json`，删除前校验
  `owner`、`run_id`、`fixture_id` 与 `activeVersion`。`--retain` 时保留该
  fixture 与状态文件，直到 `cleanup.sh --delete-services` 清理。

云端解包后直接使用现有入口：

```bash
unzip go-agent-naming-integration-linux-amd64-bin-20261222-114300.zip  # 换成实际构建时间戳
cd go-agent-naming-integration-linux-amd64-bin-20261222-114300
export POLARIS_SERVER=your-polaris-host
# Pushgateway 不在 http://$POLARIS_SERVER:9091 时需要设置：
export POLARIS_PUSHGATEWAY_ADDRESS=http://your-pushgateway:9091
# run ID 自动生成并打印在输出中
bash integration/cloud/run-e2e.sh

# 监控模式示例：
bash integration/cloud/run-e2e.sh --monitoring-mode=pull
bash integration/cloud/run-e2e.sh --monitoring-mode=none

# 保留全部测试和监控进程、远端服务、Skill 与资源，直到显式清理：
bash integration/cloud/run-e2e.sh --retain

# 验证真实 polaris-go AgentDiscoveryAPI：
bash integration/cloud/verify-auto-discovery.sh \
  --server="$POLARIS_SERVER"

# 或保留指定套件：
bash integration/cloud/run-retained.sh \
  --suite=a2a,a2a-dynamic-skill,a2a-auto-discovery,mcp,skill,skill-console,a2a-agentcard,agentcard-skill,a2a-v0

# 打包日志回传本地分析：
bash integration/cloud/pack-logs.sh --run-id <run-id>

# 云端清理（带 --delete-services）：
bash integration/cloud/cleanup.sh --delete-services --force --polaris-server "$POLARIS_SERVER"

# 只清理指定 run：
bash integration/cloud/cleanup.sh --run-id <run-id> --delete-services --force --polaris-server "$POLARIS_SERVER"
```

`run-e2e.sh` 将汇总输出写入 `integration/cloud/.logs/<run-id>.log`。每个 suite
会先列出预编译二进制中的测试，再为每个用例启动独立进程。每个用例在
`integration/cloud/.logs/<run-id>/<suite>/<case>/` 中运行，其中 `log/` 保存该进程的
stdout/stderr 和 Polaris SDK 日志，`polaris/` 保存已持久化的 LocalCache 数据。
套件结束后默认通过 `integration/monitoring/run-cloud-push.sh` 执行真实监控验证
（`--monitoring-mode=pull` 时使用 `run-local-pull.sh`），监控日志位于
`integration/cloud/.logs/<run-id>-push` 或 `<run-id>-pull`。
相互独立的 AgentCard 子测试也使用单独的 case 目录。子进程使用该 case
`processes/` 下的独立目录，并各自拥有 `log/` 和 `polaris/`。

每次运行结束时（包括失败和 `--retain` 运行）都会生成并打印完整执行报告。
人工可读报告位于 `integration/cloud/.logs/<run-id>/analysis.txt`；机器可读数据
包括 `manifest.json`、`summary.json`、每个用例的
`<suite>/<case>/result.json`，以及监控运行时的 `monitoring/result.json` 和
`monitoring/summary.json`。报告包含开始/结束时间、退出码、通过/失败总数、
每个用例的状态、退出码、是否保留、耗时和日志路径，以及监控验证结果与
series/samples 数量。retained 用例到达 `KEEP` 标记后记为 passed 且
`retained=true`；在标记前退出或超时的用例记录对应失败状态和退出码。

默认还会在报告写完后生成
`integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz` 及对应的
`.sha256` 校验文件。可用 `--no-archive` 跳过归档，或用
`POLARIS_E2E_ARCHIVE_DIR` 指定其他输出目录。`summarize-results.sh` 可基于已有
运行目录重新生成 `summary.json` 和 `analysis.txt`；`pack-logs.sh` 仍保留用于
手动重新打包日志。

汇总验证会将 `TestA2AAutoDiscoverySearchInvalidationAndInvocation` 路由到
`a2a-auto-discovery.test`。该二进制使用 `integration,polaris_agent_discovery`
构建并调用真实 `polaris-go` `AgentDiscoveryAPI`。`a2a.test` 会跳过同一用例，
因此 raw gRPC 目录版本和 SDK-backed 版本不会重复运行。

`verify-auto-discovery.sh` 将汇总日志写入
`integration/cloud/.logs/<run-id>-auto-discovery.log`。测试进程使用
`integration/cloud/.logs/<run-id>-auto-discovery-run/`，目录隔离方式相同。

`run-retained.sh` 使用 `integration/cloud/.retained/<run-id>/<suite>/`，目录隔离
方式相同。相互独立的 AgentCard 多协议子测试使用单独的 retained 进程。
`pack-logs.sh` 将这些目录汇总到
`integration/cloud/dist/go-agent-naming-logs-<run-id>.tar.gz`，附加运行元数据，
并排除包含 token 的 retained env 文件。

`run-e2e.sh --retain` 不再同步等待用例进程退出，而是为每个用例启动独立
进程，等待其 `KEEP` 标记后继续下一个用例；进程清单写入
`integration/cloud/.retained/<run-id>/manifest.tsv`，监控阶段以
`--keep-processes` 运行。命令返回后，测试进程、Provider、监控进程、远端
服务、已发布 Skill 与监控资源全部保留，直到执行
`integration/cloud/cleanup.sh --delete-services`。

云测试机只有在目标服务端开启鉴权时才需要配置北极星 token；
`build-package.sh` 不会写入 token 或 access-bearing URL。

## 保留进程和资源

需要在断言通过后继续检查服务、Skill 或 Provider 进程时，可使用统一入口的
`--retain`，或使用 retained 运行器：

```bash
POLARIS_SERVER=your-polaris-host \
  bash integration/cloud/run-e2e.sh --retain

POLARIS_SERVER=your-polaris-host \
  bash integration/cloud/run-retained.sh \
  --suite=a2a,a2a-dynamic-skill,a2a-auto-discovery,mcp,skill,skill-console,a2a-agentcard,a2a-v0
```

每个选中的套件在独立分离进程中运行，断言成功后进入 keep 模式并保持阻塞。
run ID 和进程 manifest 保存在 `integration/cloud/.retained/<run-id>/`。该命令不会
自动清理。使用相同 run ID 和套件重跑时，会复用已有 KEEP job 和已发布且
归属本轮的共享 Skill fixture；独立运行应使用新的 run ID。
每个 retained suite 和子进程都在 run 目录下拥有独立的 `log/` 与 `polaris/`，
因此进程保留期间和停止后，`pack-logs.sh` 都能收集 SDK 日志和持久化缓存。

全量云端验证优先使用 `run-e2e.sh --retain`，指定子集时使用
`run-retained.sh`，不要用 `verify-auto-discovery.sh --keep`。两者在 SSH 断开后都会保留进程，
并在出现 KEEP 标记后返回。A2A 自动搜索用例会在同一个 retained 测试进程中
保留协调者、两个 Provider、SDK 连接、心跳和远端注册。
`--suite=skill` 会启动 `skill`（published 显式引用）、`skill-mounted`
（预挂载）、`skill-console`（重复请求复用安装缓存）以及
`a2a-dynamic-skill`（注册后挂载并动态刷新）；`--suite=a2a` 同时包含
`a2a-dynamic-skill`，`--suite=a2a-agentcard` 同时包含 `agentcard-skill`。
这些 Skill 场景全部复用 `run-retained.sh` 自动准备的一份共享 Skill，不再为
每个用例创建 `<服务名>-skill@1.0.0`。

无需 Polaris 地址，直接停止 retained 进程：

```bash
bash integration/cloud/cleanup.sh \
  --run-id inspect-01 \
  --stop-processes
```

该命令不会调用 Console 清理逻辑。retained 测试收到 SIGTERM 后会执行正常的
`t.Cleanup`，因此通常会在优雅停止过程中删除本轮服务和实例。只有进程被中断
或强制杀死、导致资源残留时，才需要使用下面的完整清理命令。

统一停止 retained 进程并删除本轮远端资源：

```bash
bash integration/cloud/cleanup.sh --delete-services --force --polaris-server "$POLARIS_SERVER"
```

该命令会停止所有记录的 retained 测试进程与监控进程，清理监控运行目录中的
Agent/MCP 服务与 Contract，并扫描 `fixtures.json` 清理共享 Skill；删除前
会校验 `owner`、`run_id`、`fixture_id` 与 `activeVersion`。可用 `--run-id`
限定单次运行；不带 `--run-id` 时扫描 `integration/cloud/.logs` 与
`integration/cloud/.retained` 下所有已记录运行。

## 清理被中断的运行

正常测试会在 `t.Cleanup` 中清理自己的服务，共享 Skill fixture 由
`run-e2e.sh` 在退出时清理。如果测试进程被强制
终止，可以用启动日志里的 run ID 清理剩余的 `gan-e2e-<run-id>-*` 资源：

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

按 run ID 清理会删除 A2A 服务、MCP 服务及其 Service Contract、各 Skill
场景服务、A2A AgentCard 服务、AgentCard 多协议与挂载 Skill 场景服务、
两个真实目录 Agent Provider 和已发布 Skill。自定义运行可以额外传
`--service` 和 `--skill`。

## 资源归属

每次运行创建的服务和 Skill 名称都包含 run ID。共享 namespace 不存在时
自动创建，测试结束后保留。

每个测试都会反注册自己的 Provider，并删除自己的 AI_AGENT 或 MCP_SERVER
服务；测试不再创建或删除 Skill。云端准备的一份共享 Skill 记录在
`fixtures.json`，`--retain` 期间测试进程保持阻塞、`t.Cleanup` 不执行，
共享 Skill、服务与实例全部保留；`cleanup.sh --delete-services` 停止进程后
按归属记录删除残留资源。清理挂在 `t.Cleanup` 上，因此断言失败后也会执行，
不会影响后续无关运行。

本目录不能替代部署发布门禁、远端 CI 或跨版本兼容测试。真实服务前置条件
不满足时测试会失败，不会用 mock、skip 或降级断言隐藏。

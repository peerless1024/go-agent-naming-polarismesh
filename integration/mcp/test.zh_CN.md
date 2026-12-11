[English](test.md) | 中文

# MCP metadata、Service Contract、发现与 Pool

## 测试函数

- `TestMCPMetadataContractDiscoveryAndPool` 验证注册、发现和工具调用，并检查
  两个 Tool、两个同名 Resource 和一个 Prompt 的契约上报及读回。
- `TestMCPContractLifecycle` 验证同版本更新、空目录跳过、版本隔离和实例反注册。

见 [e2e_test.go](e2e_test.go)。

## 拉起的进程

| 进程 | 数量 | 作用 |
| --- | --- | --- |
| 预构建测试二进制 | 1 | 启动 MCP Streamable HTTP Server、注册 metadata、采集并上报 Service Contract、发现实例并调用工具 |
| MCP Server | 进程内 | 使用真实 `trpc-mcp-go` Streamable HTTP handler 和 loopback listener |
| Polaris | 外部 | 通过 `POLARIS_SERVER` 提供，测试不启动 Polaris Server |

该用例没有独立 MCP Server 或 Client 进程。测试在同一进程内保留 Server 和
Pool，便于稳定验证 wire、注册写入、发现和清理。

## 注册的服务与资源

| 资源 | 值 |
| --- | --- |
| Namespace | 默认 `go-agent-naming-e2e` |
| Service | `gan-e2e-<run-id>-mcp`、`gan-e2e-<run-id>-mcp-lifecycle` |
| 类型 | `MCP_SERVER` |
| 实例 | 发现用例 1 个；生命周期用例按场景启动实例 |
| 实例 host | `127.0.0.1` |
| 业务端口 | 随机 loopback MCP 端口 |
| 实例 protocol | `mcp-streamable-http` |
| 实例 version | `1.0.0`、`2.0.0` |
| Metadata | `mcp-server-name`、`mcp-protocol-version`、`mcp-endpoint-path` |
| Endpoint path | `/mcp` |
| Service Contract | type `mcp`，包含 interfaces、content digest 以及完整的 Tool/Resource/Prompt 正文 |

## 调用关系

```text
测试 MCP Server ─► 启动本机 MCP listener
        └─► WrapRegistry.Register ─► Polaris 注册 MCP 实例
                                 └─► 读取本机目录 ─► 上报契约

测试 ConsumerAPI / MCP Pool
        │
        ├─► Polaris Discover ─► MCP 实例 ─► tools/call(echo)
        │
        └─► ConsumerAPI.GetServiceContract ─► 校验契约正文、摘要和接口
测试 Console HTTP ─► 按契约 ID 核对落库的 Feature
```

Pool 独立通过服务发现选择 MCP 实例并调用原生 `echo` 工具；Contract 查询通过
`ConsumerAPI` 完成，不经过本地 MCP listener。

测试会先启用 `provider.reportServiceContractEnable`，确保走真实的
`ProviderAPI.ReportServiceContract` 路径。

## 用例

### [用例 1.1 metadata 与注册]

测试创建 MCP_SERVER 服务，通过 `PrepareRegistryConfig` 配置静态 endpoint，再用
`WrapRegistry` 注册实例。

预期：能看到一个健康实例，包含 MCP 服务名、protocol version、endpoint
path 和 `mcp-streamable-http` protocol。

### [用例 1.2 Contract 采集与上报]

实例注册成功后，包装器连接本机 MCP 路由，读取 Tools、Resources 和 Prompts，
并通过 `ProviderAPI` 上报 type 为 `mcp` 的契约。
声明包含 `echo`、`add` 两个 Tool 的输入和输出 Schema、两个名为 `guide` 且
URI 不同的 Resource，以及必填的 Prompt 参数。

### [用例 1.3 Pool 发现与工具调用]

操作：使用真实 `ConsumerAPI` 创建适配层 MCP Pool，刷新到实例可用，并用
`integration` 调用 `echo`。

预期：工具结果包含 `mcp|<service>|integration`。

### [用例 1.4 Contract 查询]

通过 SDK 核对正文、SHA-1 摘要和接口，并逐项比较五条 Feature 的 ID、描述和
JSON 正文。通过 Console 按契约 ID 读回后，再逐项比较
Feature 的 type、name、description、content 和启用状态。

### 契约生命周期

- 反注册实例并等待 SDK 查不到该实例，再确认原契约仍可查。
- 用同服务同版本再次注册，核对契约 ID 相同、摘要变化、Feature 替换。
- 用空目录启动同版本实例，核对原契约的摘要和修订号保持原值。
- 上报 `2.0.0`，分别查询两个版本的契约 ID 和目录。

## 验证方式

测试断言：

- 实例 metadata `mcp-server-name`、`mcp-protocol-version` 和
  `mcp-endpoint-path`。
- MCP 实例 protocol 和健康状态。
- Contract type、digest 和 interfaces。
- Tool `echo`、`add` 的 ID、描述、输入 Schema 和输出 Schema。
- 两个 `guide` Resource 的 ID、描述、URI、MIME type，以及第一条的大小。
  Polaris 按 URI 区分这两条记录，声明中的展示名仍为 `guide`。
- Prompt `summary` 的 ID、描述、参数列表和必填标记。
- Console Feature 的 type、name、description、content 和启用状态。
- Pool 发现和工具调用成功。
- 服务类型与所有权清理正确。

## 清理

在 `t.Cleanup` 中反注册实例、关闭 HTTP Server，再用已知契约键和服务名清理
测试资源。共享 namespace 保留。保留模式运行发现与调用用例，收到退出信号后才清理。

## 运行

在适配仓根目录运行，并填入可访问的 Polaris 地址。

```bash
GOWORK=off POLARIS_SERVER=your-polaris-host \
  go test -tags=integration \
  -count=1 -v -timeout=10m ./integration/mcp
```

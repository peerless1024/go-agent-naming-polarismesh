[English](README.md) | 中文

# 集成测试

远端套件通过 `integration` build tag 隔离。云端部署脚本、共享 fixture、打包、
日志收集和清理统一位于 [`cloud/`](cloud/README.zh_CN.md)。

| 套件 | 真实依赖 | 验证重点 |
| --- | --- | --- |
| [a2a](./a2a) | 北极星、loopback A2A | AgentCard metadata、发现、流式输出、取消、真实 Agent 目录搜索、动态挂载 Skill |
| [mcp](./mcp) | 北极星、loopback MCP | MCP metadata、Service Contract、发现、Pool 工具调用 |
| [skill](./skill) | 北极星 Skill 数据面、loopback A2A | 复用共享已发布 Skill、预挂载、重复调用和 `skill_load` 模型注入 |
| [a2a-agentcard](./a2a-agentcard) | 北极星、loopback A2A | 多版本与多协议 AgentCard、挂载 Skill 写入 AgentCard |
| [a2a-v0](./a2a-v0) | 北极星、loopback A2A v0.2.5 | v0.2.5 接口选择、单次/流式调用与 Pull 指标 |
| [monitoring](./monitoring) | 仅回环 fixture | A2A、MCP 的 Pull 数值准确性和 Push 推送成功 |

## 本地构建与运行

```bash
make -C integration build
```

二进制产物位于 `integration/bin/<os>-<arch>/`。需要隔离日志、自动准备共享
fixture、真实监控和统一清理时，请使用 [`cloud/`](cloud/README.zh_CN.md)
下的入口。

所有 Skill 场景复用同一份已发布共享 Skill，不会为每个用例单独创建或发布
Skill。直接运行测试二进制前需先导出共享 fixture：

```bash
export POLARIS_SERVER=your-polaris-host
export POLARIS_SKILL_NAME=<published-skill-name>
export POLARIS_SKILL_VERSION=<active-version>
```

例如运行预构建的 Skill 二进制：

```bash
"integration/bin/$(go env GOOS)-$(go env GOARCH)/skill.test" \
  -test.count=1 -test.v -test.timeout=10m
```

远端运行要求 Discovery gRPC、Console HTTP 和 Skill gRPC 可用。Token 只从
环境变量读取：

| 变量 | 用途 | 默认值 |
| --- | --- | --- |
| `POLARIS_SERVER` | 北极星主机 | 必填 |
| `POLARIS_GRPC_PORT` / `POLARIS_HTTP_PORT` / `POLARIS_SKILL_GRPC_PORT` | 各端点端口 | `8091` / `8090` / `8094` |
| `POLARIS_TOKEN` | 默认 SDK/Console/注册 Token | 空 |
| `POLARIS_CONSOLE_TOKEN` / `POLARIS_SKILL_TOKEN` / `POLARIS_SERVICE_TOKEN` | 分 API Token 覆盖 | 回退到 `POLARIS_TOKEN` |
| `POLARIS_E2E_NAMESPACE` | 测试 namespace | `go-agent-naming-e2e` |
| `POLARIS_E2E_TIMEOUT` | 单次操作超时 | `30s` |

## 云端文档

- [Cloud README (English)](cloud/README.md)
- [云端测试说明（中文）](cloud/README.zh_CN.md)
- [云端测试清单与通过标准](cloud/test.md)
- 各套件的进程、注册服务和断言细节见各子目录的 `test.md` / `test.zh_CN.md`。

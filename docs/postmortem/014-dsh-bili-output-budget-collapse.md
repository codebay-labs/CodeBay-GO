# 014 - `dsh` 开启 `billion-context` 后输出预算塌缩至 1024 及 `llm-pi-ai` 补丁整块覆盖

- **日期**：2026-12-27
- **级别**：P1
- **领域标签**：`acp-lifecycle`
- **涉及文件**：`internal/bilicontext/engines.go`、`internal/bilicontext/manager.go`、`internal/bilicontext/bilicontext_test.go`

## 现象与影响

启用 `billion-context` 的 `dsh` 成员在长会话中（代理层已正常完成数十次折叠、上游实际输入远低于窗口上限）仍出现：

- 连续输出空回复（思考 token 耗尽 `max_tokens=1024`，无正文也无工具调用）；
- 手动 `/compact` 触发 `compress` 工具参数被截断成非法 JSON（`kind=truncated`），连败 3 次触发熔断。
- 若用户在 `cordis.patch.yml` 为 `llm-pi-ai` 配置了回环 HTTP 网关与完整模型字段，旧版 overlay 补丁会丢弃 `api`、`apiKeyEnv`、`models`、`defaultMaxTokens` 及其他非回环 provider。

## 根因分析

1. **纯代理模式丢失 `dsh` 身份与输出上限头**：`internal/bilicontext/engines.go` 曾固定注入 `BILI_NATIVE_DSH=0`，不加载 `dsh-native.js`，导致请求不带 `x-bili-plugin: dsh` / `x-bili-plugin-max-output`。代理侧无法将请求识别为 `dsh` 通道，`dsh` 本地未折叠历史撑大后把 `max_tokens` 动态扣减并锁死在 `1024`，触发不到中段塌缩恢复（`#3438`）。
2. **未向代理注入已知模型输出上限**：托管 `billion-context` 启动时未设置 `BILI_LAUNCHER_MODEL_MAX_OUTPUTS`，对不在代理内置注册表里的官方模型（如 `deepseek-flash`）及用户配置里的自定义模型缺少首轮 `outputCeiling` 兜底。
3. **局部 `llm-pi-ai` 补丁违背整块替换语义**：`dsh` 的 `applyPatches` 对 `config` 执行整块替换而非深度合并，旧版 `writeDSHOverlayPatch` 仅写出 `providers.<name>.baseURL` 会抹掉其他配置项。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）
envMap["BILI_NATIVE_DSH"] = "0"
// 仅写出 partial config:
// - id: llm-pi-ai
//   config:
//     providers:
//       local-gw:
//         baseURL: http://127.0.0.1:<port>/bili/http://127.0.0.1:3425/v1

// 正确做法
// 1. EnsureRunning 发现默认及 cordis.patch.yml 中的输出上限，经 BILI_LAUNCHER_MODEL_MAX_OUTPUTS 传给托管代理。
// 2. 存在 dist/agent/dsh-native.js（或目标 profile/patch 已挂载）时切换为 BILLION_CONTEXT_ATTACH 原生 attach 模式，
//    清除 BILI_NATIVE_DSH / BILLION_CONTEXT_PLUGIN / BILI_PROVIDER_REWRITES，按需插入 bili-native 与 bili-compaction-gate，
//    配套写出 command-compact disabled、preset-* 门控与不覆盖用户自定义的重试策略，不再写出 llm-pi-ai 补丁。
// 3. 仅在无 dsh-native.js 的降级路径下，克隆最后一个 llm-pi-ai 完整 yaml.Node config 后原地改写回环 HTTP baseURL。
```

## 防回归措施

- 新增/更新定向单测：`TestPrepareAgentAllSixEngines`（降级模式完整保留 `llm-pi-ai` 配置）、`TestPrepareAgentDeepSeekNativeAttachAndGates`（含空格路径 `file://` URL 编码、环境变量清理与全部门控）、`TestPrepareAgentDeepSeekSkipsDuplicateNativeAndCustomRetry`（bundle 已装、patch 已挂载/自定义 `llm-deepseek`、缺失 gate 文件跳过 preset 注入）、`TestLauncherModelMaxOutputsDiscovery`（`!!js` 兼容、模型上限发现、缓存隔离与环境变量覆盖）。
- 后续涉及 `internal/bilicontext` 的 `dsh` 改动须保持 `dsh` 原生 attach 路径、完整 `yaml.Node` 克隆语义以及真实 `dsh` ACP 初始化冒烟验证。

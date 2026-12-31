# 031 - 内置上下文代理的 TLS 响应分帧和控制面隔离

- **日期**：2026-12-31
- **级别**：P1
- **领域标签**：`acp-lifecycle` / `ssh-remote` / `context-engine`
- **涉及文件**：`internal/contextengine/proxy.go`、`route.go`、`egress.go`、`internal/contextlaunch/builtin.go`、`modelwindow.go`、`internal/acpservice/context_window.go`

## 现象与影响

启用内置百万上下文后，Codex ACP 报 workspace routing discovery failed；相同执行端关闭该功能时可以完成任务。项目记录中实际 ACP 使用 Codex 0.172。错误发生在模型请求前，并非模型上下文超限。

## 根因分析

旧 MITM HTTP/1.1 响应写入器剥离上游 Transfer-Encoding，无 Content-Length 时靠 TCP 断开结束响应，TLS 连接未正常结束。真实 Codex 0.172 隔离夹具使用相同模拟 JSON：固定长度响应进入预期的 workspace 选择错误，chunked 响应触发通用 workspace routing discovery failed。修复后两种响应均进入预期选择流程，Basic CONNECT 鉴权保持开启。该夹具复现了相同错误机制；未截获生产真实响应，不能据此声称生产已恢复。

## 错误模式 vs 正确修复

- 不可将 chunked/SSE/HTTP2 response 改写为无明确边界的 TLS body；正常响应采用明确 Content-Length 或 HTTP/1.1 chunked，完整响应才写终止块，TLS 正常关闭，截断保持失败。
- 控制面和非模型 POST 保持原始请求、认证、状态及 Location，不进入上下文压缩；无 WebSocket 桥接时明确 426 由客户端回退，不伪造流式成功。
- 保留每路由 Basic 令牌、目标 authority 和连接撤销约束；公开 HTTPS DNS/IP 检查并固定已检查地址。仅确切配置的私有 IP 绑定保留，其他局域网 Provider 原有受控 HTTP 路径保持不变，OAuth 登录域限定隧道透传。
- 模型实际有效窗口来自执行端已确认目录或运行时 usage；未知 Provider 不借用同名官方模型窗口，不将逻辑百万历史当作真实模型窗口。

## 防回归措施

- `TestControlPlaneAndTLSResponseFraming`、`TestMITMTruncatedResponseRemainsTruncated`、`TestPublicEgressRejectsPrivateAndPinsDNS`、`TestExplicitProviderPrivateIPScopedToOneRoute`、`TestCodexOAuthBlindTunnelRestrictedAndRevoked`。
- 可选真实客户端验证（macOS，使用本机已安装的 0.172 二进制、隔离假账号、仅回环网络）：`CODEBAY_TEST_CODEX_0172=/absolute/path/to/codex go test ./internal/contextengine -run TestCodex0172WorkspaceTransport -count=1 -v`。未安装 CLI 的 CI 跳过此项，普通 HTTP/TLS 夹具仍必跑。
- `TestBuiltinContextCodexExecutorWindow`、`TestCodexBudgetBelongsToWireModel`、`TestPrepareBuiltinCodexExplicitHTTPSProviderPreservesAuth`、`TestPrepareBuiltinOMPAndUnsupportedPreserveNativeEnvironment`，以及 Claude、OpenCode、DeepSeek、Antigravity 原有协议和启动回归。

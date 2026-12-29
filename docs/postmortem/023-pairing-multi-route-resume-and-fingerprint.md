# 023 - 三路配对丢桌面指纹与恢复监听误发二维码

- **日期**：2026-12-29
- **级别**：P1
- **领域标签**：`chatbridge`, `android`, `daemon`
- **涉及文件**：`internal/chatbridge/pairing.go`、`internal/daemoncmd/pairing.go`、`internal/daemoncmd/pairing_ext.go`、`android/src/main/java/com/codebay/chat/Bridge.kt`、`android/src/main/java/com/codebay/chat/core/SessionStore.kt`、`android/src/main/java/com/codebay/chat/core/ChatViewModel.kt`、`android/src/main/java/com/codebay/chat/core/ChatRepository.kt`

## 现象与影响

三路配对（Tailscale / 中继 / 局域网）引入 v3 二维码后出现三类状态问题：

1. 手机经 v3 的 Tailscale 线路配对成功时，会话只保存无 TLS 固定的 Tailscale 端点，丢弃了二维码里的桌面证书指纹。之后切换到中继或局域网线路时无法校验并重建候选连接；再次扫码时也无法向同一桌面证明旧设备身份，会新增重复设备记录。
2. 已配对手机在 daemon 重启、`chat.pair.resume` 或独立模式中继重连时，局域网启动与中继连接回调无条件触发新二维码签发，界面出现不应存在的新一次性码，违反“恢复已有监听不生成配对码”的持久化约束。
3. Tailscale 端点到无 Tailscale 独立端点的切换会重建 Pairing 并丢弃所有已配对会话，手机仅因桌面网络形态变化就需要重新扫码。

## 根因分析

- 原 `Bridge` 的 proof 匹配只按“线路端点 + TLS 指纹”判断，默认线路为 Tailscale 时 `fingerprint()` 为空，`SavedSession` 也没有独立字段保存桌面指纹，导致凭证在后续线路间流转时丢失。
- `syncRoutesLocked(issueCode)` 在 `startLANLocked`、`serveExitedLAN`、`watchRelay` 中一律传 `true`，将“同步线路”与“用户显式刷新/启动”混为一谈；恢复监听时线路刚就绪即生成新码。
- `bindLocked` 只要端点变化就调用 `Retire(true)`，未区分“更换 Tailscale 监听地址”与“有/无 Tailscale 独立模式互切”。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）：恢复/后台重连时顺带签发新二维码
startLANLocked(...)
syncRoutesLocked(true) // Resume 触发也会生成 code

// 正确做法：只有显式 Start/Refresh/保存配置等待首码时才签发，
// 用 awaitInitialCode 表达待签发状态；Resume 与后台重连只同步线路。
c.awaitInitialCode = true
syncRoutesLocked(false)
```

```kotlin
// 错误模式（禁止再写）：只保存线路指纹，经 Tailscale 配对时丢失桌面指纹
SavedSession(endpoint, token, tlsFingerprint)

// 正确做法：单独保存桌面证书指纹；TLS 线路按指纹固定，Tailscale 等未固定线路
// 仍携带桌面指纹，但旧令牌 proof 只发往已固定线路或原 Tailscale 端点。
SavedSession(endpoint, token, tlsFingerprint, routes, routePreference, desktopFingerprint)
```

## 防回归措施

- Go：`internal/chatbridge/pairing_routes_test.go`（`TestPairingRoutesPayloadKeepsCodeAndValidates`、`TestPairingStandaloneRoutesPersistAcrossRestart`）、`internal/daemoncmd/pairing_routes_test.go`（`TestPairingStandaloneLANStartPairAndResume`、`TestPairingStandaloneRelayStartAndResumeDoesNotIssueCode`、`TestPairingRoutesSyncAcrossTailscaleLANAndRelay`）覆盖线路共享码、探测不消费码、跨重启授权恢复、恢复/重连不签发新码及三路同步。
- Android：`PairingLifecycleTest.multiRouteQrKeepsDesktopFingerprintRoutesAndPreferenceAcrossRestartAndRepair`、`MultiRouteTest`（v3 解析/路由安全校验、桌面指纹 proof 规则、会话编解码、只读换线、显式偏好、写不重放）覆盖指纹持久化、线路偏好重启恢复与同桌面轮换不增设备。
- 约束：任何后台恢复/重连路径不得签发一次性码；任何未固定线路不得向非原端点发送旧令牌 proof。

# 021 - Android 重新配对提前清空旧授权导致重复设备记录

- **日期**：2026-12-29
- **级别**：P1
- **领域标签**：`chatbridge`, `android`
- **涉及文件**：`android/src/main/java/com/codebay/chat/core/ChatViewModel.kt`, `android/src/main/java/com/codebay/chat/Bridge.kt`, `internal/chatbridge/pairing.go`

## 现象与影响

桌面端同一手机多次重新配对后出现多条相同地址的授权记录，甚至占满设备名额。服务端虽已支持 `previous_token` 原地轮换，但手机端实际入口总是拿不到旧令牌，每次都被当成全新设备配对；重新配对失败或取消时还会丢失原本可用的旧授权，导致用户无法自动恢复旧连接。

## 根因分析

1. `ChatViewModel.openScreen()` 进入 `Connect`/`Scan` 时调用 `resetSession()`，后者执行 `sessions.clear()`，因此用户点「重新配对」或进入扫码页的瞬间，加密存储中的旧令牌已被删除；`submitQr()`/`submitManualRelay()`/`pairLan()` 随后读取 `loadPairingProof()` 必然为空。
2. `unpair()` 未区分「取消配对」与「重新配对」，在 `repair=true` 时也先调用远端 `/unpair` 撤销旧令牌，服务端记录已被删除，后续无法轮换。
3. 扫码页/失败页的用户取消（xmark）和系统返回只回到连接页，没有恢复仍有效的旧会话。

## 错误模式 vs 正确修复

```kotlin
// 错误模式（禁止再写）：进入配对入口即丢弃凭证，repair 先撤销远端
resetSession(screen) { sessions.clear(); clearCache() }
if (repair) { repository.unpair(); sessions.clear(); openScreen(Scan) }

// 正确做法：配对流程只解除运行时连接；repair 保留旧凭证并进入扫码，
// 仅在匹配桌面的配对成功且本地加密保存成功后才替换旧授权
resetSession(screen) { /* detach bridge/jobs/state only */ }
if (state.repair) { openScreen(Scan); return }
```

`Bridge.matchingProofToken()` 仅在目标桌面证书指纹一致（v1 Tailscale 为端点一致且均无指纹）时发送旧令牌，异桌面配对请求不携带旧令牌，避免泄露授权；用户取消、配对失败、旧桌面无响应或本地保存失败时旧授权保持不变；仅显式取消配对成功、清除本机或 HTTP 401 才清理凭据。

## 防回归措施

- 新增 `android/src/test/java/com/codebay/chat/PairingLifecycleTest.kt`：
  - `scanNavigationRetainsSavedAuthorizationUntilMatchingRotation`
  - `leavingOrFailingRepairKeepsOldAuthorization`
  - `manualRelayAndLanRetainThenRotateOnlyForSameDesktop`
  - `localSaveFailureKeepsOldAuthorization`
  - `explicitUnpairForgetAndUnauthorizedClearCredentials`
- 通过真实 `ChatViewModel` 公共入口（扫码、手动中继、局域网、重新配对、返回、取消）驱动，而非仅测试 `matchingProofToken` 纯函数；后续修改配对生命周期需保持这些回归通过。

# 022 - 配对轮换提前撤销旧令牌导致跨端丢授权与重复设备

- **日期**：2026-12-29
- **级别**：P1
- **领域标签**：`chatbridge`, `android`
- **涉及文件**：`internal/chatbridge/pairing.go`, `internal/chatbridge/session_store.go`, `internal/chatbridge/server.go`, `android/src/main/java/com/codebay/chat/core/ChatViewModel.kt`, `android/src/test/java/com/codebay/chat/PairingLifecycleTest.kt`

## 现象与影响

同一台手机重新配对时，桌面端在返回新令牌的同一事务里删除旧令牌。若手机本地加密保存失败、配对响应在网络上丢失或进程在保存前退出，旧授权已经失效而新授权尚未落盘；手机仍持有旧令牌，后续请求被 `401` 清理凭据，重试配对没有可用的 `previous_token`，桌面端再次新增同地址设备记录，可能占满设备名额。Android 配对测试里的 `FakePairing` 未模拟服务端授权撤销，因此没有暴露该跨端不一致。

## 根因分析

1. `Pairing.rotateSessionLocked` 以新令牌摘要替换 `sessions` 中的旧摘要并立即持久化，签发响应尚未送达手机，旧令牌就已不可用。
2. 缺少“已签发但尚未被手机使用”的待定状态；服务端无法区分客户端已安全保存新令牌与响应丢失。
3. 会话撤销路径只按 active 令牌或设备 ID 删除记录，没有覆盖待定令牌。
4. 鉴权路径只做布尔判断，无法把待定令牌的首次认证与旧令牌撤销放在同一个持久化提交里，也不能把持久化失败与无效令牌区分开。
5. Android 测试替身没有维护服务端设备/令牌状态，只记录请求参数，无法验证重试、响应丢失与首次认证提交。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）：签发新令牌时立即删除旧令牌，后续保存失败无法恢复
delete(p.sessions, oldKey)
p.sessions[newKey] = entry
return token, p.saveLocked()

// 正确做法：同设备轮换先挂待定令牌并保留 active；首次鉴权时原子提交
entry.pendingKey = newKey
entry.hasPending = true
p.sessions[activeKey] = entry
if err := p.saveLocked(); err != nil { rollback }

// AuthenticateSession(token)
// active -> 更新 LastSeen 返回成功
// pending -> 克隆状态，删除 active key，提升 pending 为 active，saveLocked 失败则回滚并返回 error
// 未命中 -> 无效令牌
```

- 签发阶段只写 `pending_digest`，持久化文件仍只保存摘要；`previous_token` 可命中 active 或 pending，命中时保留设备 ID 和首次配对时间，将手机出示的令牌作为有效授权，再签发下一枚待定令牌，不增加设备名额。
- 待定令牌首次通过鉴权时原子升为 active 并删除旧 active；持久化失败整体回滚并返回 `500`，不返回 `401`，避免手机误清凭据；旧 active 仍可使用。
- 响应丢失或手机保存失败时旧 active 保持有效；旧证明重试会替换待定令牌而不新增设备；服务端重启后 active 与 pending 摘要都恢复，手机保存的待定令牌在首次鉴权时仍可提交。
- 撤销设备、按旧令牌或按待定令牌取消配对都删除整条记录（含待定状态）；并发提交流程由配对互斥锁串行化，只有一个提交生效。
- 缺 `previous_token` 的旧客户端与旧桌面端 `400` 回退行为保持兼容。

## 防回归措施

- Go 单元测试：`internal/chatbridge/pairing_test.go` 覆盖原地轮换保留设备标识与名额、满额不驱逐、连续轮换替换待定令牌、并发提交、按设备/旧令牌/待定令牌撤销；`internal/chatbridge/session_store_test.go` 覆盖重启恢复待定令牌、提交持久化失败回滚后重试；`internal/chatbridge/pair_server_test.go` 覆盖响应丢失后旧令牌可用、重试替换待定令牌、重启后首次鉴权提交、提交失败返回 `500` 且旧令牌保持有效；`internal/chatbridge/lan_test.go` 覆盖局域网轮换同样保留旧令牌直到提交。
- Android `PairingLifecycleTest.kt` 的 `FakePairing` 改为维护服务端 active/pending 设备状态，新增 `ServerTransport` 模拟首次鉴权提交与失败，覆盖提交持久化失败保留旧授权、响应丢失后重试不新增设备且旧令牌最终失效、保存待定令牌后应用重启首次鉴权提交。

## 连续重配时响应丢失

手机已保存待定令牌 B，但首次刷新中断。若再次配对时直接用 C 覆盖 B，响应丢失后手机仅有的 B 将失效，重试会新增设备。现在出示 B 即确认 B，撤销原令牌 A 和签发 C 在同一次持久化中完成。写入失败恢复 A 和 B。回归用例为 `TestSavedPendingRetryLoss` 和 `savedPendingProofSurvivesLostSecondResponse`。

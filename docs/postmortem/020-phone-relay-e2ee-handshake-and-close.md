# 020 - 手机中转 E2EE 握手失败与响应被提前截断

- **日期**：2026-12-29
- **级别**：P0
- **领域标签**：`relay`、`android`、`ci-flaky`
- **涉及文件**：`android/src/main/java/com/codebay/chat/RelayE2ee.kt`、`internal/relay/server.go`、`internal/relay/kotlin_interop_test.go`

## 现象与影响

Android 手机通过中转连接桌面 daemon 时，外层 WebSocket 握手成功但首帧即被服务端关闭，内层 TLS 1.3 握手报 `EOFException`，真实手机无法连接。修复握手后，连续发起的请求仍会随机出现 `HTTP response missing`：服务端正常写回了响应，但中转在收到桌面的关闭信号后立即关闭手机连接，队列中的加密响应帧被丢弃。

## 根因分析

1. `RelayE2ee.kt` 的客户端帧在三种长度分支都写入了掩码 key 和异或数据，却没有在第二字节设置 `MASK` 位（`0x80`）。Go 中转按 RFC 6455 判定客户端帧非法并关闭连接。
2. 桌面隧道在 `Connection: close` 响应写完后立即向中转发送 `close` 控制帧；中转 `closeDesktopStream` 删除流后直接关闭手机 WebSocket，没有等待写协程把 `ps.out` 中已入队的响应密文帧刷出。Go 测试客户端偶尔抢先读完，Android 客户端更容易命中截断。
3. 原测试只用 Go 模拟手机客户端，没有覆盖真实 Android Kotlin 客户端，也没有连续请求关闭路径。

## 错误模式 vs 正确修复

```kotlin
// 错误模式（禁止再写）：写入掩码数据但漏设 MASK 位
out.write(payload.size)

// 正确做法：所有客户端帧都设置 MASK 位，并完整处理分片与控制帧
out.write(0x80 or payload.size)
```

```go
// 错误模式：收到桌面 close 后立即杀掉手机连接，丢弃已入队响应
ps.close()

// 正确做法：先刷空 ps.out 再发送正常关闭帧并关闭连接
ps.drainAndClose()
```

## 防回归措施

- `RelayFrameTest` / `RelayMessageTest` 校验三种长度与 close 帧的 MASK 位，并覆盖分片重组、交错 ping/pong、非法控制/续帧、掩码服务端帧与关闭帧。
- `TestKotlinAndroidClientInterop` 使用真实 Android 编译产物 `RelayE2ee` 对接 Go `NewServer`/`NewTunnel`，连续完成 140 KiB 请求响应、`pair`、`requestJson` 与 401 错误路径。
- 修改 Android 后按序执行 Gradle 单测/构建；Go 侧定向运行 `./internal/relay/` 并更新 `make build`。

## 后续排查：慢速手机和空闲隧道

手机端写出速度低于桌面端时，32 帧队列短暂满载就会触发关闭，已排队的响应也被丢弃。即使桌面没有主动关闭流，手机仍可能读到截断的响应。另一个风险是无心跳的空闲 WebSocket 被代理回收，桌面无法及时发现，且每次断线后等待重连的时间不断累积。

中继队列满时最多等待 500 毫秒腾出空间，避免长期阻塞同一桌面的其他流。桌面每 15 秒发出 Ping，45 秒未收到 Pong 则重新连接，成功注册后重置退避。Android 对中继只读传输失败补试一次，证书错误和写入不重试。

`TestRelayBurstDoesNotDropPendingResponse` 覆盖满队列短暂阻塞，`relayRecoversOneInterruptedReadAndNeverRetriesSend` 覆盖只读恢复和写入不重放。中继端队列修复需要更新自建服务器。

## 后续排查：桌面方向短暂队列拥塞（2026-12-31）

发布前 macOS CI（52895612827）在 384 KiB 内层 WebSocket 请求中偶发收到正常关闭帧、未收到任何响应。桌面侧 `tunnelStream.deliver` 的入站队列满时立即关闭连接，与此前已修复的手机侧队列问题对称；内层 WebSocket 的 TLS 分帧可短暂堆满队列。新增 `TestTunnelBurstDoesNotDropPendingRequest` 以容量 1 的队列确定性复现，修复前失败。双向共享最长 500ms 的有界排队等待，消费者恢复后继续完整有序传输；持续阻塞仍关闭，避免影响其他复用流。

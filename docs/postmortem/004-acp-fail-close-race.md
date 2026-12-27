# 004 - ACP 失败路径提前关闭子进程导致 `onExit` 吞掉失败态

- **日期**：2026-12-18
- **级别**：P1
- **领域标签**：`acp-lifecycle`, `ci-flaky`
- **涉及文件**：`internal/acpservice/service.go`

## 现象与影响

macOS CI 上随机出现 15 秒超时：调用方等待 ACP 启动失败事件，但收到的却是普通退出事件，失败原因丢失。

## 根因分析

后台 run 在检测到启动失败后，如果在调用统一 `fail()` 之前先执行了 `client.Close()`，子进程退出回调 `onExit` 会抢先将 `closed` 置为 `true` 并广播普通退出事件，导致随后执行 `fail()` 时因 `closed == true` 而被短路，吞掉了真实的 failed 终态广播。

## 错误模式 vs 正确修复

```go
// 错误模式：先关客户端再调 fail()
client.Close()
s.fail(sess, err) // 可能已被 onExit 抢先置 closed=true

// 正确做法：统一由 fail() 先原子写入 failed 终态并广播，再关闭客户端
s.fail(sess, err)
```

## 防回归措施

- 终止路径统一收敛到 `fail()`（v2.6.3）。
- 广播事件统一携带显式 `Reason`（`turn_failed` / `reset` / `turn_cancelled`），禁止用裸 `ready`/`closed` 重载业务语义。

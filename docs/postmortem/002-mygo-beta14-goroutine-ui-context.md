# 002 - 后台回调跨 goroutine 写 UI 引发 panic 与事件丢失

- **日期**：2026-12-18
- **级别**：P0
- **领域标签**：`mygo-ui`, `ci-flaky`
- **涉及文件**：`internal/app/`

## 现象与影响

macOS CI 及桌面端偶发 `ui.OnFrame called outside a window`、`slice bounds out of range` panic，以及输入框/按钮点击事件随机丢失。

## 根因分析

`mygo v1.0.0-beta.14` 的全局 UI / reactive Context 栈不是 goroutine-safe 的。频道 hub、SSH/LSP 补全、文件监听等后台回调 goroutine 直接修改视图字段、写入 `ui.Signal` 或调用 `ui.OnFrame` / `ui.AfterFrame` / `ui.Current`，破坏了主线程渲染上下文。

## 错误模式 vs 正确修复

```go
// 错误模式：在后台回调 goroutine 中直接写 UI signal
onHubEvent := func(ev channels.ChangeEvent) {
    a.channelSig.Set(ev) // 跨 goroutine 竞争
}

// 正确做法：统一走 a.post 切回 UI 线程
onHubEvent := func(ev channels.ChangeEvent) {
    a.post(func() {
        a.channelSig.Set(ev)
    })
}
```

> 注意：有 UI 上下文（窗口或 headless Tester）的测试桩回调同样必须走 `state.post`；无 UI 的纯逻辑测试不要在桩回调里嵌套 `post`（同步 `a.post` 已持有 `stateMu`，嵌套会导致死锁）。

## 防回归措施

- 为无窗口/独立挂载子视图统一绑定受 `modelCtxMu` 保护的 `modelContext`（v2.6.7）。
- 共享 UI 状态改动统一用 `go test -count=3` 排除时序 flake。

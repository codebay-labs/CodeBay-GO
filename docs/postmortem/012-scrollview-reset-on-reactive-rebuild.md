# 012 - 响应式重建下无状态 ScrollView 导致状态更新时滚动条回跳顶部

- **日期**：2026-12-26
- **级别**：P1
- **领域标签**：`mygo-ui`、`ci-flaky`
- **涉及文件**：`internal/app/app.go`、`internal/app/panel_style.go`、`internal/app/gitworkbench_dialogs.go`

## 现象与影响

在 `wbUpdateModal` 中批量更新多个仓库时，每完成一个仓库、状态从“拉取中”刷新为“已完成”，仓库勾选列表的滚动位置就会跳回顶部，用户无法在当前视野里继续观察进度；仓库越多、弹窗内列表越长，问题越明显。同样的现象也出现在其他位于响应式重建区域内的 `ui.ScrollView()` 弹窗、浮层与侧栏面板中，表现为勾选、筛选、进度刷新或后台数据到达后滚动条回到顶部。

此外，如果为了修复该问题而在视图构建里使用 `ui.ScrollState{}` 零值，一旦调用 `.TrackScroll(&st)` 会直接 panic，因为零值 `ScrollState` 的内部 signal 指针为 `nil`。

## 根因分析

`mygo beta.14` 的 `watchModel` / `watchUI` / `DynamicOn` 会在依赖值变化时重建整个子树。子树中裸建的 `ui.ScrollView()` 没有通过 `.TrackScroll(...)` 绑定外部持久化状态，旧容器销毁后新建的容器只能从 `(0, 0)` 开始布局；因此每次状态更新都会把滚动位置清零。

共享封装 `panelDialogList` / `panelFormScroll` 之前也在内部直接创建裸 `ui.ScrollView()`，所有调用方（如 `wbUpdateModal` 的仓库列表）都继承了该问题。修复必须同时满足两点：

1. `ScrollView` 绑定到 `App` 上按稳定 key 缓存的持久化 `*ui.ScrollState`（由 `a.scrollState(key)` 惰性创建并做 512 个 key 的环形淘汰）。
2. 仅在真正打开全新弹窗时调用 `a.resetScrollState(key)` 重置；进度刷新、勾选、筛选等响应式重建期间不能重置。

## 错误模式 vs 正确修复

```go
// 错误模式（禁止再写）：响应式重建会重新创建无状态 ScrollView，滚动位置归零
ui.ScrollView().Style(...).Children(func() {
    for _, name := range []string{"service-01", "service-02"} {
        ui.Text(name)
    }
})

// 错误模式（禁止再写）：零值 ScrollState 内部 signal 为 nil，TrackScroll 会 panic
var st ui.ScrollState
ui.ScrollView().TrackScroll(&st).Style(...)

// 正确做法：共享封装强制传入持久化 *ui.ScrollState
panelDialogList(p, a.scrollState("wb-update-repos"), 220, 210, func() {
    for _, name := range []string{"service-01", "service-02"} {
        ui.Text(name)
    }
})

// 正确做法：只在打开全新弹窗时重置对应 key
a.resetScrollState("wb-update-repos")
```

## 防回归措施

- 新增 `TestScrollPositionPreservedAcrossReactiveUpdates`：挂载含 16 个仓库的更新弹窗，滚动列表后模拟仓库完成拉取并触发 `refreshModel()`，断言滚动偏移没有回到 0。
- 新增 `TestNoUntrackedScrollViewsInApp`：扫描 `internal/app` 下所有非测试 `.go` 文件，要求每个 `ui.ScrollView()` 都在 `.Children(` 之前通过 `.TrackScroll(...)` 绑定持久化状态，否则报告精确的 `file:line`。
- 在 `AGENTS.md` 的「CI 高发错误」与 `CLAUDE.md` 的「CI 高发错误速查」中写入硬约束：响应式子树内的 `ui.ScrollView()` 必须绑定持久化 `*ui.ScrollState`，共享封装 `panelDialogList` / `panelFormScroll` 强制要求传入 `*ui.ScrollState`。

## 2027-01-02 补充：整页成果预览返回与虚拟聊天列表

独立成果预览工作区会卸载原来的 `ui.List`；新列表默认 `FollowEnd`，仅保留 topic ID 并不能保留旧阅读位置。打开前记录首个可见行的真实消息 ID 和窗口内相对视口偏移，退出后按 ID 定位，并在实际布局后修正偏移；若旧页被新消息挤出有限缓存，则恢复原历史页，而显式定位来源仍按所选成果版本跳转。开关消息串也不能写进主时间线 shell key，否则会重挂列表。回归 `TestDesktopArtifactPreviewRestoresReadingPosition` 使用真实发布文件、长对话及超过 200 条新消息的缓存淘汰，覆盖两种返回入口、显式来源定位以及原行偏移恢复。

## 2027-01-02 补充：历史阶段向后分页的跳转目标

历史导航切换 `historyMode` 会重新挂载主时间线。若 `syncChannelTimeline` 在 shell key 已改变的同一次更新中清空 `scrollTarget` 并滚动旧列表，新列表会默认 FollowEnd，导致原先短暂可见的目标在布局结束后又跳到历史页末尾。shell 变化时保留目标给新挂载的列表消费。回归需在动画和布局稳定后验证原始请求及后续回复真实可见，不能只在首帧检查存在性。

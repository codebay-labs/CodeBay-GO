# `mygo` 补丁治理与同源问题映射

CodeBay Go 与 `yetone/alma` 同源使用 `github.com/egoist/mygo`（当前 `go.mod` 版本 `v1.0.0-beta.14`）作为跨平台原生桌面引擎。本文档用于统一沉淀 `mygo` 已知坑点、Alma `third_party/mygo` 同源补丁对照以及本地 vendor 触发门槛，避免重复踩坑。

---

## 一、治理原则（最小侵入）

1. **默认不提前 vendor**：只要问题能在业务层（如稳定 `Key`、`a.post` 主线程投递、防抖/缓存） cleanly 绕开，保持 `go.mod` 直接依赖上游 `mygo`，避免平白背负上游同步成本。
2. **明确触发 vendoring 的门槛**：仅当出现以下情形之一时，才在 `third_party/mygo` 建立本地 replace 补丁库：
   - 底层原生崩溃（如 CoreText/AppKit/Win32 `SIGSEGV`、`EXC_BAD_ACCESS`）且无法在业务层规避；
   - 文本测量/排版性能瓶颈（如大文档滚动/高频流式输出下主线程卡顿）根因在 `mygo` 内部无缓存或锁竞争；
   - 跨平台控件行为缺失（如中文 IME、剪贴板、滚轮/触控板惯性、焦点传递）上游尚未发版。
3. **补丁可追踪性**：每个合入 `third_party/mygo` 的补丁必须在本文档登记「补丁编号、根因、上游 PR/Issue 状态、对应 `docs/postmortem/` 编号、升级回撤条件」，每次升级 `mygo` 版本时逐条核验是否可删除。

---

## 二、当前已知 `mygo v1.0.0-beta.14` 问题与对策

| 问题域 | 现象 / 风险 | CodeBay Go 当前对策 | 关联复盘 | Alma `third_party/mygo` 对照参考 |
| :--- | :--- | :--- | :--- | :--- |
| 后台 goroutine 操作 UI 上下文 | 后台协程直接调用 `app.Post` / `window.SetTitle` / `View` 导致竞态或崩溃 | 所有跨线程 UI 更新统一通过 `a.post(...)` 投递回主线程 | [002-mygo-beta14-goroutine-ui-context.md](postmortem/002-mygo-beta14-goroutine-ui-context.md) | 同类主线程派发约束 |
| 响应式列表/输入框重建掉焦 | 状态切换触发 `Key` 变更，输入框/滚动条被卸载重挂，丢失焦点与滚动锚点 | 保持容器 `Key` 稳定，用内部状态驱动内容更新 | [003-mygo-reactive-key-remount-focus-loss.md](postmortem/003-mygo-reactive-key-remount-focus-loss.md) | `ThreadLedger` + 稳定 `sendKey` 锚点 |
| CoreText 文本测量与排版缓存 | 超长消息流/代码 Diff 高频重排时，重复创建 `CTFramesetter` 消耗主线程 CPU | 当前通过流式节流（150ms）+ 分页加载控制渲染规模 | — | Alma 在 `third_party/mygo` 对 CoreText 排版测量加了缓存层，后续大流式输出卡顿时可优先对照引入 |
| 内嵌 WebView 生命周期竞态 | WebView 清理回调在后台线程触发导致 `SIGSEGV`（Alma `bp_genui_widget.go` 曾踩坑） | CodeBay Go 避免在消息气泡里直接内嵌多实例 WebView，优先使用原生控件或右侧阅读列单一承载 | — | 若后续做 GenUI 卡片，必须通过 `a.post` 严格串行化销毁顺序 |

---

## 三、启用 `third_party/mygo` 补丁的标准流程

当满足「一、治理原则」中的触发门槛时，按以下步骤操作：

1. 将当前版本的 `mygo` 源码检出或拷贝至 `third_party/mygo`（保持干净基线 commit）。
2. 在 `go.mod` 中添加：
   ```go
   replace github.com/egoist/mygo => ./third_party/mygo
   ```
3. 每个修复单独提交，commit message 前缀使用 `mygo-patch: <简述>`，并在本文档「补丁登记表」新增一行。
4. 必须同时验证 macOS 本地构建（`make build`）与跨平台无 CGO 编译门禁（`CGO_ENABLED=0 GOOS=linux go build ./...` / `GOOS=windows`）。
5. 向上游提交 PR；待上游发布包含该修复的新版本后，在升级 `mygo` 时删除对应补丁并移除 `replace`（若补丁清零）。

---

## 四、补丁登记表

> 当前状态：**0 个本地补丁**（直接使用上游 `github.com/egoist/mygo v1.0.0-beta.14`）。

| 补丁编号 | 影响文件 | 根因与修复摘要 | 关联 Postmortem | 上游状态 / 回撤条件 |
| :--- | :--- | :--- | :--- | :--- |
| *(暂无)* | — | — | — | — |

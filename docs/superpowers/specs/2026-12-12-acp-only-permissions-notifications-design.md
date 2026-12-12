# 纯 ACP 架构清理、权限排队生效与审批通知设计规格

日期：2026-12-12

## 1. 背景与目标

CodeBay Go 已将主要 AI 会话工作流迁移至 ACP（Agent Client Protocol）对话时间线。本次迭代聚焦三件事：

1. **全面转向纯 ACP 架构**：保留普通项目 Shell 终端（右栏打开 shell），彻底删除原有终端 Agent 启动/恢复路径、`acpMode` 开关、自定义 Agent（`.codebayagent`）、DeepSeek 嵌入式 WebView（`webtab` / `dshembed`）以及不支持 ACP 的内置 Agent（Pi）。只保留 6 个内置 ACP Agent：`Claude Code`、`Codex`、`OpenCode`、`DeepSeek`、`Antigravity`、`OMP`。
2. **权限模式排队/打断与自动生效**：在会话运行中切换权限模式时，走与「跟进队列 / 立即打断（Queue / Steer）」一致的链路——默认排队在本轮结束后、下一轮发出前自动切换；支持一键「立即打断并切换」；同时按 `(remote, agentKind)` 持久化用户最后选择的权限模式，下次新开会话自动应用。
3. **ACP 审批与通知闭环**：补全后台/失焦系统桌面通知（含工具/命令/提问正文摘要、点击直达对应项目和会话、提示音控制、Dock 角标与窗口闪烁）、全模式应用内待审批浮条与侧栏角标、审批快捷键与 Elicitation 同等提醒。

---

## 2. 模块一：彻底移除终端 Agent，保留纯 ACP 与普通 Shell

### 2.1 保留范围
- 6 个内置 ACP Agent：`claudeCode`、`codex`、`openCode`、`deepSeek`、`antigravity`、`omp`。
- 右栏「在当前目录打开 Shell」及普通 Shell 终端标签（`Sessions.OpenShell`、普通 Shell 的 `libghostty` 终端显示与 daemon PTY 通道）。

### 2.2 删除范围
- **ACP 开关**：移除 `settings` 里的 `acpMode` 开关（前端设置页 `settingsAgentModeSwitch`、`acpEnabled` / `acpEnabledFor` / `acpModeGlobal` / `acpModeIn`）。读取旧 `settings.json` 时宽容忽略废弃字段 `acpMode`、`customAgents`、`dshEmbeddedView`，保证平滑升级。
- **终端 Agent 路径**：移除 `startTerminalSession`、终端模式创建/恢复 Agent 会话（`Sessions.Open` 的 Agent CLI 启动、`startSessions` 里的终端分支、终端标题注意力轮询 `tickAttention`、`Restart` 的终端 Agent 路径、`launch` 的非 ACP CLI 启动参数拼装若仅用于终端 Agent 则一并清理）。
- **内置 Pi**：移除 `agentsession.Pi`、`launch.Pi`、`agentadapters/pi*.go`、`settings/schema.go` 默认项、图标与相关测试。
- **自定义 Agent**：移除 `internal/app/custom_agents*.go`、`internal/app/plugins*.go`、`internal/app/settings_custom.go`、`internal/agentadapters/custom*.go`、设置页「添加 Agent」入口及 `launch.CustomAgent`。
- **DeepSeek WebView**：移除 `internal/app/webtab*.go`、`internal/dshembed/`、`tabKindWeb`、`IsWeb()` 及相关字段与退出清理钩子。

---

## 3. 模块二：ACP 权限模式排队、打断与持久化生效

### 3.1 协议与 Daemon 侧状态机（`internal/acpservice`、`internal/protocol`）

在 `acpservice` 中定义统一的权限变更结构体：

```go
type PendingPermission struct {
    Kind     string `json:"kind"`               // "config" | "mode" | "auto_approve"
    ConfigID string `json:"config_id,omitempty"` // when Kind == "config"
    Value    string `json:"value,omitempty"`     // config/mode target value
    Enabled  bool   `json:"enabled,omitempty"`   // when Kind == "auto_approve"
}
```

- **RPC 扩展**：
  - `StartParams` 新增 `InitialPerm *PendingPermission`（`json:"initial_permission,omitempty"`）：daemon 在 `NewSession` / `LoadSession` 成功后、发送首条 `Prompt` 前，直接把初始权限下发给 ACP 进程（若当前值已等于目标值则跳过）。
  - `SetConfigParams` / `AutoApproveParams` 新增 `When string`（`""` / `"auto"` / `"queue"` / `"steer"`）：
    - 当会话处于 `StatusReady` 时：立即下发权限变更，清空任何 `pendingPerm`。
    - 当会话处于 `StatusRunning` 或 `StatusNeedsInput` 时：
      - 若是 `SetAutoApprove(enabled=true)` 且未显式要求 `queue`：立即开启并放行当前所有挂起审批（与现有体验一致，无需打断）。
      - 其余权限变更（`configID == "mode"`、原生 `mode`、或 `SetAutoApprove(enabled=false)`）：
        - `When == ""` / `"auto"` / `"queue"`：记录到 `sess.pendingPerm`（若与当前已生效权限一致则清除 `pendingPerm`），发出 `MetaEvent`，**不中断当前轮次**。
        - `When == "steer"`：记录到 `sess.pendingPerm` 并立即执行打断（设置 `cancelling = true`、释放挂起审批与提问、调用 `client.Cancel`），待本轮 unwind 后立即切换权限。
  - 新增 RPC `agent.pendingPermission`（`MethodAgentPendingPerm`），支持 `action: "apply_now" | "cancel"`：
    - `apply_now`：当存在 `sess.pendingPerm` 且会话运行中时触发打断（`Cancel`），本轮 unwind 后立刻应用；若已空闲则直接应用。
    - `cancel`：清除 `sess.pendingPerm` 并推送 `MetaEvent`。
- **原子生效时机**：
  - 在 `prompt()` 的 goroutine 收尾阶段（正常完成、取消或错误后回到 `StatusReady`），**严格先于 `s.drainQueue(sess)`** 调用 `s.applyPendingPermission(sess)`。
  - `applyPendingPermission` 取出并清空 `sess.pendingPerm`，向 ACP 进程下发 `SetMode` / `SetConfigOption` 或更新 `autoApprove`，成功则推送 `MetaEvent`；失败则在时间线写入错误条目并通过 `StatusEvent` 提示，不静默吞错。
  - 紧接着调用 `s.drainQueue(sess)`，确保下一条排队提示词 100% 运行在新权限下。
- **元数据与快照同步**：
  - `MetaEvent` 与 `Snapshot` 携带 `PendingPermission *PendingPermission` 字段，确保远程重连、多端同步与页面刷新状态一致。

### 3.2 客户端 UI 与偏好持久化（`internal/app`）

- **待切换权限条**：在输入框上方（与 `agentComposerQueueBar` 同位置/风格），当 `tab.agentPendingPerm != nil` 时展示：
  - 文案：`权限将切换为 <名称> · 本轮结束后生效`
  - 按钮：「立即生效（打断）」（调用 `agent.pendingPermission` `apply_now`）与「取消」（`cancel`）。
  - 权限按钮在有待切换权限时显示目标态提示（如小琥珀点/箭头提示），打开菜单可继续覆盖新选项，选回当前已生效模式时自动取消排队。
- **偏好持久化**：
  - 按 `permPrefKey(remote, agentKind)` 存入 `remoteCache` 的 `"perm_pref"` 命名空间（SQLite 持久缓存，不受 15 分钟 catalog 过期影响）。
  - 每次用户主动切换权限（无论空闲立即切、运行中排队切，还是封面预选）均保存偏好。
  - 打开封面或新开会话时：从偏好中预填 `tab.agentAutoApprove` / `tab.pendingConfig` / `InitialPerm`，并在 `agent.start` 时携带 `initial_permission`，保证无论是否预起封面，新会话首轮即自动生效。

---

## 4. 模块三：ACP 审批与通知闭环

### 4.1 窗口焦点追踪与精准触发（`internal/app/platform.go`、`agenttab.go`）
- 在 `AttachPlatform` 绑定 `win.OnFocus` / `win.OnBlur` / `win.OnMinimize` / `win.OnHide`，结合 `win.IsFocused() && win.IsVisible() && !win.IsMinimized()` 维护 `windowFocused` 状态。
- 窗口聚焦时自动调用 `win.FlashFrame(false)` 清除任务栏闪烁，并刷新当前激活会话的未读标记。
- **触发条件**：当通知总开关打开，且满足 **窗口未聚焦** 或 **非当前可见会话（不同 tab 或处于 Code/Git 模式）** 时触发：
  1. `EventAgentRequest`（新 `request_id`）：标题 `需要审批：<会话/项目>`，副标题为 Agent 名，正文为工具名 + 命令/路径摘要（如 `执行命令：go test ./...`）。按 `(tabID, "req", requestID)` 去重，同一会话队列中连续出现下一条不同 `request_id` 时也会提醒。
  2. `EventAgentElicit`（新 `request_id`）：标题 `需要你回答：<会话/项目>`，正文为 `req.Message` 摘要。按 `(tabID, "elicit", requestID)` 去重。
  3. `StatusEvent`（`StatusRunning`/`StatusNeedsInput` → `StatusReady`）：标题 `已完成：<会话/项目>`，正文为会话标题。
  4. `StatusEvent` / `ExitEvent`（进入 `StatusFailed`）：标题 `会话出错：<会话/项目>`，正文为错误摘要。
- **通知选项与声音**：
  - `NotificationOptions` 正确填充 `Title`、`Subtitle`、`Body`、`Group`、`Silent: !playSound`。
  - 仅在 `playSound == true` 时触发 `mygo.Shell.Beep()`。
  - 窗口未聚焦且收到审批/提问请求时，调用 `mygo.App.Dock.Bounce(false)` 与 `win.FlashFrame(true)`。
- **点击通知直达**：
  - 点击回调切到主线程：若 `tabID` 存在，切换 `a.switchProject(tab.ProjectID)` → `a.switchMode(workspace.Agent)` → `a.setActiveRun(tabID)` → `a.showWindow()`。

### 4.2 Dock 角标、托盘与全模式全局审批栏
- **待审批汇总方法 `a.pendingApprovalTabs()`**：汇总所有存在 `agentRequest != nil` 或 `agentElicit != nil` 或 `agentStatus == StatusNeedsInput` 的 ACP 会话及其总待处理数 `count`。
- **Dock & 托盘同步**：在状态/审批/提问变更与 `syncPlatform` 时同步 `mygo.App.Dock.SetBadge(count)`（0 时置空 `""`）；托盘菜单置顶高亮等待审批的会话，并在菜单标题/项中标明 `[待审批]`。
- **Activity Rail 角标**：在左栏顶部模式切换的 Agent 按钮上显示待审批数字角标（琥珀色徽标），即使身处 Code 或 Git 模式也能一眼看到。
- **全模式全局待审批浮条**：
  - 当处于非 Agent 模式（`Code` / `Git`）或当前 Agent 标签不是待审批标签时，在主内容区顶部显示紧凑待审批条：展示 `N 个会话等待审批/回答`，列出各会话胶囊（含 Agent 图标 + 会话名 + 工具摘要）。
  - 点击任一胶囊立即记录 `returnAnchor`（若来自 Code/Git），切到对应项目与会话；审完后可按 `⌘[` 一键返回原代码/Git 页面。

### 4.3 审批快捷键与通知设置页整理
- **快捷键**（当当前激活会话为 ACP 且存在 `tab.agentRequest != nil` 时生效）：
  - `⌘↩`：允许一次（优先选 `allow_once`，回退第一个 allow 选项；注意当输入框为空时或无草稿优先审批，避免和发消息冲突，且在审批卡按钮上标注快捷键提示）；
  - `⇧⌘↩`：始终允许（`allow_always`，存在该选项时）；
  - `⌘⌫`（当输入框为空时）：拒绝（`reject_once` / `reject_always`）；
  - `⌥⌘]` / `⌥⌘[`：在所有待审批会话之间跳转。
- **通知设置页**：
  - 清理旧终端专属的「安静阈值（quietThreshold）」说明或 UI 项（保留 schema 宽容读取旧配置），调整文案为面向 ACP 会话的「审批、提问、完成与错误提醒」；
  - 新增「发送测试通知」按钮，点击发送一条即时测试通知并反馈结果。

---

## 5. 验证计划
- 分模块编写 Go 单元测试覆盖 `internal/acpservice`、`internal/app`、`internal/launch`、`internal/agentadapters`、`internal/settings`。
- 每阶段执行 `make test`，最终全量执行 `make test` 与 `make build`，确保 `build/darwin-arm64/` 产物为最新。

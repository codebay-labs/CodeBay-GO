# 频道（Channels）：按项目分群的跨端 ACP 协作群聊设计规格

日期：2026-12-13 ・ 状态：已授权实现

## 1. 背景与目标

CodeBay Go 已具备纯 ACP 架构（内置 Claude Code、Antigravity、Codex、OpenCode、DeepSeek、OMP）、SSH 远端 daemon 与 `cbvfs` 按需挂载目录能力。但在日常开发中，「远端算力/模型侧（如服务器上的 Claude / agy）」与「本地环境侧（如 Mac 本机编译验证、公司内网 VPN 数据查询、本地 Skills）」仍停留在各自独立的单聊会话里，需要人工复制粘贴来回传递结果。

本功能在左侧 Activity Rail 新增第 4 个工作模式——**频道（Channels，`⌘4`）**，以**按项目分群的群聊**方式打通本地与远端 ACP Agent 协作：
1. **按项目分群**：围绕具体项目创建协作频道（如 `CodeBay-GO / #主开发群`），频道内自由编排本地与远端 ACP 成员。
2. **成员独立配置与热更新**：每个成员绑定唯一的项目地址（本地路径或某台 SSH 远端主机 + 远端路径）、ACP Agent 类型、唯一 `@handle`、人设（Persona）、职责（Role）、技能清单（Skills）与自动审批偏好，群内随时可新增、编辑、启停或移除，下次发言立即生效。
3. **`@提及` 接力 + 可选主理人**：用户在群里 `@某成员` 精准触发；不 `@` 任何人时自动派给群指定的「默认主理人」；成员回复结束后解析文本中的 `@handle` 自动接力给下一个成员（支持并行 `@` 多人、设最大自动接力轮次防死循环、支持随时暂停与人工插话）。
4. **本地 Hub 中枢 + 外部通道预留**：复用 CodeBay Mac 已同时握有本地 `agentRPC` 与远端 `remoteBackend.agent` 的双向 ACP 控制面，无需额外网络穿透；核心引擎独立于 UI（`internal/channels`），预留 `ChannelAdapter` 接口供后期对接飞书/Slack/企微等外部机器人。

---

## 2. 模块与包边界

### 2.1 数据路径（`internal/paths`）
- 新增 `paths.ChannelsDB() string`：`filepath.Join(DataDir(), "channels.sqlite")`。

### 2.2 工作模式（`internal/workspace`）
- 扩展 `workspace.Mode`：
  - `Agent` (0, `⌘1`)
  - `Code` (1, `⌘2`)
  - `Git` (2, `⌘3`)
  - `Channels` (3, `⌘4`)
- `Valid()` 更新为 `m >= Agent && m <= Channels`；`App.modeFace` 由 `[3]int` 扩展为 `[4]int`。

### 2.3 核心引擎包（`internal/channels`，纯 Go、无 UI 依赖）
拆分四个职责清晰的文件：
1. `types.go`：领域模型与外部适配器接口
   - `Channel`：`ID`, `ProjectKey`, `Name`, `Description`, `LeadMemberID`, `MaxAutoHops`（默认 6）, `Members []Member`, `ExternalBindings []ExternalBinding`, `CreatedAt`, `UpdatedAt`。
   - `Member`：`ID`, `ChannelID`, `Handle`（群内唯一 `@` 标识）, `DisplayName`, `AgentKind`, `Remote`（空串=本地，否则 SSH Host）, `WorkDir`（唯一项目地址）, `Role`（职责）, `Persona`（人设）, `Skills []string`（技能标签）, `AutoApprove bool`, `Enabled bool`, `SessionID string`, `ConfigVersion int`, `LastSeenMsgID int64`。
   - `Message`：`ID`（自增 int64）, `ChannelID`, `SenderType`（`user` / `member` / `system` / `external`）, `SenderID`, `SenderName`, `SenderKind`, `SenderRemote`, `Source`（默认 `codebay_ui`）, `Text`, `Mentions []string`, `Tools []ToolSummary`, `Status`（`streaming` / `done` / `error` / `cancelled`）, `Error`, `Hop int`, `CreatedAt`。
   - `ExternalBinding`：预留外部 IM 绑定元信息（`Provider`, `ExternalID`, `Name`, `Enabled`, `MetaJSON`）。
   - `ChannelAdapter`：外部消息通道预留接口（`Name() string`, `Start(ctx, onInbound)`, `Push(ctx, OutboundEvent) error`）。
2. `store.go`：SQLite 持久化（`modernc.org/sqlite`，`SetMaxOpenConns(1)`）
   - 表：`channels`、`channel_members`、`channel_messages`、`channel_external_bindings`。
   - CRUD：频道增删改查、成员增删改查（更新配置自动递增 `config_version`，重置成员注入标记以便下次发言拿到最新人设/职责/技能）、消息追加/流式更新/分页查询/清空上下文、成员 `session_id` 与 `last_seen_msg_id` 持久化。
3. `protocol.go`：群聊提示词组装与 `@提及` 解析
   - `BuildPrompt(ch Channel, self Member, delta []Message, includeRoster bool) string`：
     - 首次激活、重启会话、或成员/群配置版本变化时，前置注入「频道背景 + 自身角色/人设/技能/工作目录 + 群内所有成员花名册（含各自 `@handle`、本地/远端位置、职责、技能）+ 群聊接力规则」。
     - 仅投递该成员 `last_seen_msg_id` 之后的增量消息（格式化为 `[发送者(@handle) · 本地/远端]: 内容`），避免全量重复灌入。
   - `ExtractMentions(text string, members []Member, selfHandle string) []Member`：
     - 忽略 fenced code block（```` ``` ````）与行内代码（`` `...` ``）中的 `@`，按成员 Handle 长度降序做大小写不敏感前缀匹配（支持中文、字母、数字、下划线、连字符），自动去重并过滤 `@自己`。
4. `hub.go`：跨端路由与接力状态机
   - 定义 `Driver` 接口（由 `internal/app` 实现，桥接本地 `agentRPC` 与远端 `remoteBackend.agent`）：
     - `SendTurn(ctx, TurnRequest) error`（启动或复用 ACP 会话并发送 prompt）
     - `CancelMember(channelID, memberID string)`
     - `CloseMember(channelID, memberID string)`
   - 用户发消息 `SendUserMessage(channelID, text, source)`:
     - 落库消息，重置本轮接力计数 `hop = 0` 与暂停状态；
     - 解析显式 `@` 命中的已启用成员；若无显式 `@` 且频道设置了已启用的 `LeadMemberID`，则路由给默认主理人；否则写一条系统提示引导用户 `@成员` 或指定主理人。
   - 流式事件回调 `OnStreamDelta` / `OnToolUpdate` / `OnTurnDone` / `OnTurnError` / `OnSessionID`:
     - 实时更新内存活跃消息并通知 UI 重绘；
     - 回合完成时落库最终文本与工具摘要，推进该成员 `last_seen_msg_id`；
     - 若本回合未暂停且 `hop < ch.MaxAutoHops`，从最终回复解析 `@mentions` 并自动派发下一跳（`hop + 1`）；若超限则插入一条系统提示消息「已达最大自动接力轮次，可手动继续 `@成员`」并停手。
   - 成员并发保护：同一成员正在运行时新消息进入该成员的待处理队列，本轮结束后合并增量再触发，绝不并发重入同一 ACP 会话。
   - 热更新规则：修改成员人设/职责/技能时保留会话，下次触发自动重新注入最新档案；若修改成员的 `AgentKind` / `Remote` / `WorkDir`，自动关闭旧 ACP 会话并清空 `SessionID`，下次触发按新地址拉起。

---

## 3. App 侧 ACP 驱动与审批通知联动（`internal/app/channels_driver.go`）

- **会话 ID 命名空间隔离**：频道成员在 daemon 上的 ACP 会话 ID 固定为 `chan:<channelID>:<memberID>`。
  - `syncAgentTabsFrom` 跳过 `chan:` 前缀会话，不污染普通 Agent 标签栏。
  - `applyAgentEvent` 入口检测 `chan:` 前缀，直接分流到 `a.applyChannelAgentEvent(ev)`。
- **双端透明路由**：
  - `member.Remote == ""` → 走本地 `a.agentRPC`，本机解析 `agent.ACPCommand(settings)`。
  - `member.Remote != ""` → 自动 `ensureRemoteBackend(member.Remote)`，走远端 `backend.agent` 并调用 `resolveRemoteACP(backend, req)` 在远端 PATH 解析启动命令。
  - 若成员已有运行中 daemon 会话，直接发 `agent.prompt`；否则发 `agent.start`（若 `member.SessionID != ""` 则携带 `resume` 尝试接回原会话）。
- **审批与交互提问（Permission / Elicitation）**：
  - 收到频道成员的 `EventAgentRequest` / `EventAgentElicit` 时：
    - 挂到对应频道与成员的待审批队列，频道顶部与聊天流底部展示内联审批卡（允许一次 / 始终允许 / 拒绝 / 回答提问），直接调用对应本地或远端 `agentClient` 的 `agent.respond` / `agent.elicit`。
    - 左侧 Activity Rail「频道」图标显示琥珀色待审批数字角标（无待审批时显示运行中成员数角标）。
    - 同步计入系统桌面通知、Dock 角标与全局待审批浮条，点击直达对应频道。

---

## 4. 界面布局与交互设计（`internal/app/channels_ui.go`）

遵循 CodeBay-GO 既有三栏卡片视觉体系（`theme.go` 令牌、`rail.go` 磨砂左栏、圆角主卡片、可折叠右栏）：

1. **Activity Rail 第 4 项（`⌘4`）**：
   - 新增线性图标 `assets/uiicons/channels.svg`（双对话气泡/频道风格，24×24、`stroke-width="1.8"`）。
   - 文案：`t("频道", "Channels")`，Tooltip：`t("频道协作", "Channels") + " ⌘4"`。
   - 徽标：有待审批时显示琥珀色待审批计数，否则显示运行中成员数。
2. **左栏（频道列表抽屉）**：
   - 顶部标题行：`频道` + 频道数胶囊 + `+ 新建频道` 按钮。
   - 搜索框：按频道名、项目名或成员 Handle 实时过滤。
   - **按项目分组展示**：每个项目一个折叠分组头（显示项目名与频道数），组内列出 `#频道名`、成员数/在线状态点、未读/运行中/待审批徽标；分组头右侧支持快速为该项目新建频道；底部支持「一键按当前项目创建默认跨端频道」。
3. **中栏（群聊主舞台）**：
   - **顶部频道栏**：`#频道名` · 所属项目胶囊 · 成员状态胶囊条（点某个成员可快速插入 `@handle ` 或查看其状态）· 「暂停/恢复接力」按钮 · 「清空上下文」按钮 · 右栏开关。
   - **审批横幅**：当该频道有成员等待权限审批或提问时，在底部输入区上方高亮弹出审批卡（显示成员名 + 本地/远端标签 + 工具/命令详情 + 允许/拒绝按钮）。
   - **消息时间线**：
     - 用户消息、成员消息（带 Agent 图标、Handle、角色标签、`本地` / `远端 · host` 位置徽章、时间戳、可折叠工具调用摘要、流式打字态、`@提及` 高亮）、系统消息（接力上限提示、配置变更提示）。
     - 每条成员消息支持「复制」「快速 `@他` 回复」。
   - **底部群聊输入区**：
     - 成员快捷 `@` 胶囊条（一键点击把 `@handle ` 插入输入框，不用手打）+ 输入 `@` 时弹出匹配成员补全菜单（上下键/点击选择）。
     - 显示当前默认主理人提示（例如「未 @ 成员时将由 `@远端Claude` 主理」），`⌘↩` 或点击发送按钮发送。
4. **右栏（频道设置与成员管理抽屉）**：
   - **频道概览卡**：频道名、所属项目、频道背景说明（可随时编辑）、默认主理人选择器、最大自动接力轮次（1–20）、以及「外部通道（飞书/Slack — 预留）」占位状态区。
   - **成员列表（支持热更新）**：
     - 列出每位成员的 Agent 图标、`@handle`、运行状态（空闲/思考中/等待审批/错误）、`本地` 或 `远端 · host` + 唯一项目目录、职责、技能标签、自动审批开关、启用开关。
     - 顶部 `+ 添加成员`，每张成员卡提供「编辑」「重置会话」「移除」操作。
   - **新建/编辑频道弹窗**与**添加/编辑成员弹窗**：
     - 成员弹窗支持从 CodeBay 已有本地/远端项目一键填充「位置 + 项目地址」，也支持自定义切换本地/远端主机与路径，完整编辑 Handle、显示名、Agent 类型（6 个内置 ACP Agent）、职责、人设、技能（逗号/换行分隔）、自动审批开关。

---

## 5. 验证计划

1. `internal/channels` 单元测试：
   - SQLite 持久化（建群、按项目分组查询、成员增删改与 `ConfigVersion` 递增、消息与游标持久化、重启重开恢复）。
   - `@提及` 解析（中文/英文/混合 Handle、代码块内 `@` 忽略、自提及过滤、多成员并行 `@`）。
   - 提示词构造（首次注入完整花名册、增量消息切片、配置更新后重注入）。
   - Hub 接力状态机（用户 `@` 触发、无 `@` 走默认主理人、成员 A → 成员 B 自动接力、并发排队合并、达到 `MaxAutoHops` 停止、暂停/取消接力、外部适配器收发钩子）。
2. `internal/workspace` 与 `internal/app` 测试：
   - `workspace.Channels` 合法性与模式切换隔离测试。
   - 频道事件分流（`chan:` 会话不污染普通 Agent 标签、流式增量更新、审批请求挂接与响应、UI 渲染烟雾测试）。
3. 工程交付硬性验证：
   - 全量 `make test` 绿灯。
   - `make build` 生成最新 `build/darwin-arm64/` 应用包。

# ACP 交互设计 v1（质感重做）

参考：t3code（apps/web/src/components/chat）、openidea（crates/ide-agent/src/timeline.rs）。
目标：把"能用的 ACP 客户端"做成"顺手的 agent 工作台"。只改交互与质感，不改协议层。

## 0. 现状问题（质感差的来源）

1. 滚动不跟随：流式输出时视口停在原地，用户手动追；回底无入口。
2. 流式无"活着"的信号：文本瞬移式追加，无光标/呼吸感；工具行只有静态点，无旋转/耗时。
3. 审批埋在时间线里：composer 无感知，无键盘路径，批准要点两次（找卡→点按钮）。
4. 运行中发消息被拒：只弹一句提示；t3code 是 queue/steer 双通道。
5. 错误无出口：error 卡只有文字，无重试；退出/断连无横幅。
6. 消息无操作：不能复制、不能引用、不能重试单轮；线程内无搜索。
7. 视觉节奏：间距/圆角/ hover 不统一，代码与 diff 无等宽与配色层次。

## 1. 时间线与流式质感（P0）

- **滚动锚定**：视口在底部附近（<80px）时新 chunk 自动跟随；用户上滚即停跟随，
  右下角浮"↓ 回最新"pill（带未读 chunk 计数），点击平滑回底。参考 t3code ChatCanvas。
- **流式光标**：最后一条 agent 消息尾部一个 1ch 宽的闪烁 caret（ticker 500ms），
  turn 结束移除；思考块标题"思考中…"带三点呼吸动画。
- **工具行状态机**：pending=旋转弧（ticker 驱动 12fps 足够），completed=✓+耗时
  （EndedMs-StartedMs，>60s 显示 m:ss），failed=✗+红；行 hover 浮现"展开输出/复制命令"。
  输出展开区等宽、tail 64KB（沿用 openidea MAX_OUTPUT）。
- **turn 分隔**：每个 user 消息起一个 turn；turn 头部右侧显示该轮总耗时与 token（usage 有则显）。
- **消息 hover 操作**：复制全文、引用（填入 composer 带 > 前缀）、重试（仅最后一条 agent 错误/结尾）。
- **线程内搜索**：⌘F 在 agent tab 内开 find bar（高亮+上下跳），参考 ThreadFindBar。
- **首帧骨架**：starting 状态显示 3 行骨架条而非空白。

## 2. 审批双表面（P1）

- 时间线卡保留（含 diff 预览展开），**composer 顶部同时出现审批条**：
  工具名+一句话+［允许一次 ⌘↵］［始终允许］［拒绝 ⌘⌫］；键盘全局生效（该 tab 在前时）。
- "始终允许"= 现有 autoApprove 开关的语义化入口（会话级），审批条上显示当前模式。
- 多 pending 排队：审批条显示 1/N，批准后滑到下一条（mygo Animate 位移）。
- 参考 t3code ComposerPendingApprovalActions / ChildThreadApprovals。

## 3. Composer 三态与 follow-up（P1）

- 发送按钮三态：空闲=↑发送；运行中=■停止；运行中且有草稿=**队列**（入队 chip 列于
  composer 上方，可编辑/删除/立即插队发送）。参考 QueuedRunsControl。
- ⌘↵ 运行中=**打断并发送**（cancel 当前 turn 后立即 prompt，保留已产出内容）；
  普通点击=入队。tooltip 写明两条路径（t3code ComposerPrimaryActions 的 steer/queue 文案）。
- ACP 无 mid-turn prompt，故 steer 用 cancel+prompt 实现；入队消息在本轮 end 后自动发出。
- 草稿按 tab 持久（已有 draft），切 tab 不丢；附件支持拖拽入 composer（paste 已有）。
- 审批条存在时 composer 输入禁用提示"先处理审批"（可键盘直接批）。

## 4. 生命周期与错误出口（P1）

- 状态横幅（时间线顶）：starting=骨架+文案；failed/exit=红横幅+［重试］［查看日志 stderr］；
  断连（daemon 掉）=琥珀横幅+［重连］。参考 ThreadErrorBanner / ProviderStatusBanner。
- 重试=重发该 tab 最后一条 user prompt（新 turn），不删历史。
- 退出码进横幅文案（exit 130=被中断 等语义化）。

## 5. 视觉节奏（P0 随做）

### 5.0 与空页面统一（用户偏好：喜欢空页面的风格）

空页面 = 水墨 wash 铺底 + 扁平文字、无卡片盒、大留白。会话页现在 wash 淡出、
改穿气泡/卡片，风格断裂。统一规则：

- **wash 不退场**：homeInkTarget 会话中不再到 1，改为停在 ~0.55（veil 半掩），
  空页面 0、会话 0.55，同一幅画同一淡入淡出通道（mygo Animate 已有）。
  终端 tab 仍退到 1（终端自己要满底）。
- **去盒化**：user/agent 消息不再穿填充气泡——user 右对齐纯文本段（略重字重），
  agent 左对齐 markdown 直接落在 wash 上；段间 24px 留白代替卡片边。
- **composer 去卡**：透明底 + 1px faint 边 radius 10，悬浮感与空页面输入区一致；
  审批条/错误条用 8%  tint 扁平行，不穿厚卡。
- 工具行/思考披露/plan 本就扁平，保持；diff chip 保持文字 chip。
- 对比度护栏：wash 半掩后正文 ink 对比 ≥ 4.5:1（veil 参数按暗/亮各调一次，render 核对）。

### 5.1 节奏 token

- 8pt 间距网格；卡片 radius 10、1px faint 边、无重投影；hover 统一 p.Hover。
- 代码/diff/命令一律等宽 11.5px；diff +绿 -红 背景 8% 透明；行号 faint。
- 动画只用 mygo Animate/ticker：回底 pill 淡入、审批条位移、caret 闪烁、spinner 旋转；
  不做布局弹簧（避免 3am 解码成本）。
- 暗色同参数换 palette，不另写一套。

## 6. 不做（YAGNI）

- 子代理卡/plan 审批增强（openidea card_activity）：等 DSH 子代理真跑起来再说。
- 语音输入、分享、mermaid、citation chip：t3code 有但我们场景无需求。
- 消息编辑/分支：协议不支持，不做假 UI。

## 7. 分期与验收

- P0：滚动锚定+回底 pill、caret、工具状态机+耗时、turn 耗时、hover 复制、骨架、
  视觉节奏 + **空页面语言统一（wash 半掩常驻、消息/composer 去盒化）**。
  验收：make render 出空页面/流式中间态/暗色三张截图核对同一语言；手测上滚停跟随/回底。
- P1：审批双表面+键盘、queue/steer、错误横幅+重试、find bar。
  验收：fake agent 测试覆盖 queue 自动发送与审批键盘路径；render 审批条截图。
- P2：拖拽附件、引用、stderr 查看、断连重连。
- 每期结束 make test + make build + render 核对，中文 commit。

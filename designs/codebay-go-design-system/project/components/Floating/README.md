380×720 r30 的 glass 展开卡与 60×36 胶囊，胶囊有常规 / 等待确认（reminderPulse）/ 完成一轮（reminderTint）三态。

## 使用指南

消费者需要提供：
- **当前项目**：名称 + 分支（projectChip，folder 图标 + 名 13 bold + git-branch + 分支 12 dim）；无项目时文案「没有打开的项目」。
- **agent 种类**：胶囊内容仅 AgentMark 20（按 agent 取原色 SVG）；无会话时胶囊文案「没有会话」。
- **会话状态**：running → 常规（None）；waiting → reminderPulse；完成一轮 → reminderTint（`floating_model.go:57-66`）。
- **model / effort / permission 文案**：statusRow 左「model · effort」10.5 dim，右 permission 10.5 Red；effort 缺省原始值 "high"，permission 缺省「默认权限」。

关键配方（不在 tokens，按 `project/AGENTS.md` 与本卡内联精确值）：
- **glass**：浅 rgba(255,255,255,.88) / 深 rgba(28,28,30,.86)；hairline 浅 rgba(255,255,255,.95) / 深 rgba(255,255,255,.10)；shadow 浅 rgba(20,20,30,.22) / 深 rgba(0,0,0,.55)。
- **展开卡边框**：仅浅色有 1px hairline，深色无边框（`floating_view.go:161-169`）。
- **tint**（DeepSeek 板）：浅 fill #EAEEFF / ink #2740B8；深 fill=mix(glass,accent,.22)=#272d4f / ink=mix(accent,white,.45)=#9daefe。置顶开启的 topButton 用 tintFill 底 + tintInk glyph。
- **胶囊提醒**：Pulse border 1.5 Red + bg mix(glass,Red,.06)=#fff3f3/#2a1e20；Tint border 1.5 mix(tint,glass,.35)=#8b9ffe/#3c4fb0；hover bg mix(glass,Ink,.06)=#f2f2f2/#28282a。
- **dragBar 把手**：36×4 r2，bg mix(glass,Ink,.22)=#cfcfcf/#4a4a4c。
- **阴影**：卡视图本身不画 shadow；预览用 `0 18px 40px` 近似窗口材质（参见 `quit_dialog.go:372` 的 Shadow(0,18,40,0,look.shadow)）。
- 预览将展开卡缩放 65%（247×468）展示，实际尺寸 380×720。

## 源路径

- `internal/app/floating_geometry.go:10-30`（380×720 r30、胶囊 60×36 r18 mark20、dragBarHeight14 / composerHeight92 / statusHeight24）
- `internal/app/floating_view.go:39-70`（glass / hairline / shadow / tint 配方）、`:75-101`（浅色 tint 板）、`:161-209`（卡 + body）、`:231-280`（projectChip / topButton）、`:288-373`（transcript / composer / statusRow）、`:387-482`（胶囊）、`:497-521`（sessionMeta）
- `internal/app/floating_model.go:57-66`（reminderFor）

手写 1:1 复刻自 `internal/app/floating_view.go`，非自动同步。

## 对比度

以下颜色对低于 4.5:1，按源码保留原值：faint #a0a0a0 / 白 ≈2.61:1，muted #777777 / 白 ≈4.48:1，red #ff3b30 / 白 ≈3.55:1。tintInk #2740b8 / #eaeeff 按源码注释设计为 ≥4.5:1。

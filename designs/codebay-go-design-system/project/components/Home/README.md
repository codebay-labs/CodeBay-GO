# Home · 首页

完整首页英雄区：水墨背景 + 56px mark + 30px 标题「一张白纸，从哪儿下笔？」+ 项目选择 + 路径 + 半透明 composer 卡 + 「继续上次」。

## 使用指南

消费者需要提供：

- 当前项目（名称、路径——路径经 shorten() 显示为 ~ 前缀）与项目切换回调。
- composer：工作区选择（主工作区/新工作树/分支名）、当前 agent（mark+名）、输入文本；发送按钮随文本非空切换实心/空闲态。
- 最近会话列表（最多 5 条：标题 + 相对时间）。
- 水墨背景两张主题图（light/dark blob），按 html[data-theme] 显隐。

## 精确规格与源路径

- 布局：`internal/app/home.go:96-126`（homeEmpty）。Column Padding(56,32,32,32) 居中；内列 MaxWidth680（--home-column-width）：mark56 r16 bg home-mark、「</>」homeMonoFont 16 bold home-mark-glyph → gap18 → 标题 30 bold LetterSpacing(-0.4) home-text → gap6 → homeProjectPicker → path homeMonoFont 12 home-path PaddingY2 → gap28 → homeComposer → homeRecent。
- 项目选择：`internal/app/home.go:130-149`。ButtonBase Padding(2,6) r6 Gap4 hover home-hover；名 16 home-muted + chevron-down13 home-muted。
- composer：`internal/app/home.go:153-193`。r18、Padding(14,14,12,16)、Gap8、bg home-card、border1 home-card-border、Shadow(0,1,2,0,near)+Shadow(0,3,10,0,far)（=--home-card-shadow）；TextArea Lines(3,12) font15 LineHeight1.6 占位「描述任务，/ 调用命令，@ 引用文件」PlaceholderColor home-placeholder。
- 工作区 chip：`internal/app/terminal.go:544-595`。h28 Padding(0,10) Gap6 r8 bg home-chip hover home-hover；label13 home-muted + chevron-down11。
- 底行：homeAttachButton `internal/app/home.go:196-210`（28×28 r6 plus14 home-muted）；composerAgentButton `internal/app/terminal.go:392-421`（h28 Padding(0,8) Gap6 r8 无底 hover home-hover，AgentMark14 + 13 home-muted + chevron11）；homeRewriteButton `internal/app/home.go:213-227`（28×28 r6 sparkles14）；newWorktreeChip `internal/app/terminal.go:836-855`（h28 Padding(0,8) Gap6 r8，on=home-chip，plus13 +「新建工作树」13 home-muted）；homeSendButton `internal/app/home.go:230-246`（36×36 r18，idle=home-send-idle-fill/glyph，有字=home-send-fill/glyph，arrow-up16）。
- 继续上次：`internal/app/home.go:260-302`。gap28；「继续上次」12 home-muted Padding(0,2)；行 h44 Padding(0,10) Gap10 r10 hover home-hover：dot8 r4 home-session-dot + 标题 14 home-text + 相对时间 12 home-muted；最多 5 条。
- 水墨：`internal/app/home.go:44-77`（drawHomeInk）。art 贴卡顶，宽=卡宽-2、高=宽/2、r14 裁切；源 jpg 2400×1200；crop side .22 / top .10 / bottom .34（保留区 56%×56%，仍 2:1）。CSS 复刻：容器 aspect-ratio 2/1 overflow hidden；img width 178.5714%、left -39.2857%、top -17.8571%。feather=底部 22% 高、24 步 alpha=t² 渐变到 ground——预览用 5 段渐变（0/.0625/.25/.5625/1）近似，视觉等价。veil 仅在宽 <900 时出现，本卡宽 912 故为 0。
- 地面色：terminalGround() `internal/app/terminal_theme.go:115-129` 默认 CodeBay Light bg #fdfdfe / CodeBay Dark bg #0f0f11（tokens 未收录，按笔记内联）；无主题时回退 palette.Surface。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

主要文本对均 ≥4.5:1（home-muted #6b6b6b 在半透明卡底上 ≈5:1）。卡外标注用 Faint #a0a0a0 / Canvas ≈2.4:1，低于 4.5:1，仅为预览标注、非 app 内容。

命令面板：680px 居中浮层，搜索行＋分组结果列表（会话/项目/命令/文件）的手写 1:1 预览。

## 使用指南

消费者需要提供：查询字符串、分组结果（组名＋条目：标题、detail、kind）、选中索引。空查询时展示各项目最近会话＋项目＋全部命令；有查询时按匹配过滤并可能出现「文件」组。

- 遮罩：全屏 rgba(0,0,0,.26)，面板居中；点击面板外关闭。
- 面板：w680（`--palette-width`）r12（`--palette-radius`）`--surface` 底 border 1 `--edge`，阴影 0 18px 48px rgba(0,0,0,.28)。
- 搜索行：h52（`--palette-field-height`）pad 0 16px gap10；search 图标 15 Faint；输入框是「面板里的一条线」——TextInput 边框色＝Surface（不可见），13px，占位「搜索会话、项目或命令」；查询非空时右侧出现 22px 清空按钮（chromeButton：r8、glyph≈11 Muted、hover `--hover`）。
- 分隔线：h1 `--separator`。
- 列表：h344（`--palette-list-height`，无结果时 52）pad6 gap1，可滚动；组头 h30 padStart14 padEnd10 底对齐，12px Faint；组头下 4px 空隙。
- 行：h34（`--palette-row-height`）pad 0 10px gap8 r8；选中＝`--selection`，悬停＝`--hover`；会话行前置 6px 圆点（agent 标识色）；标题 13px Ink 单行省略（>110 字符截断）；detail 10px Faint maxw180 单行省略。**detail 是普通 sans 字体，不是等宽**（项目 detail＝shorten(path)，会话 detail＝相对时间）。
- 空态文案：搜索中… / 输入以搜索会话和文件。/ 没有匹配的结果。（12px Faint，pad 12px 10px）。
- 键盘：↑↓ 移动选中，Enter 激活，Esc 关闭。

预览展示的是「项目无最近会话」的空查询态：项目节（CodeBay-GO 选中）＋命令节（全部 6 条命令），恰好占满 344px 列表。

## 源路径

- internal/app/palette.go:19-27（常量：width 680 / fieldHeight 52 / listHeight 344 / emptyHeight 52 / rowHeight 34 / titleLimit 110 / groupHeight 30 / radius 12）、:127-146（六条命令）、:230-234（组序）、:297-326（空查询计划）、:535-559（浮层与面板）、:561-602（搜索行）、:604-640（列表）、:654-682（行）、:684-696（空态文案）
- internal/app/icons.go:132-160（chromeButton）

手写 1:1 复刻自 internal/app/palette.go，非自动同步。

## 对比度说明（保留源码原值）

faint #a0a0a0/白 2.61（组头、detail、占位符）低于 4.5:1，按源码保留；深色主题 faint #8a8a90/#161616 为 5.27，达标。

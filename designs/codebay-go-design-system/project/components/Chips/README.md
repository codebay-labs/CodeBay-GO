# Chips · 基础控件

composer 与 dock 里的小型 chip：Agent chip（mark+名+chevron）、model/effort/approval 值 chip、dock faceTab（工作树/终端/Git）。

## 使用指南

消费者需要提供：

- Agent chip：当前 agent（决定 mark 与名称，如 Claude Code）与切换回调。
- 值 chip：图标（model=cpu、effort=sparkles、approval=lock）、当前值文案（如「DeepSeek Chat」「高」「逐次确认」「自动允许」）与下拉菜单。
- faceTab：当前激活 face 索引；face 集合为 工作树/项目文件/Git/终端/引用/提交，本卡展示前三个常用项。

## 精确规格与源路径

- Agent chip（composerAgentButton）：`internal/app/terminal.go:392-421`；h28、Padding(0,8)、Gap6、r8、无底色、hover home-hover；AgentMark14 + 字 13 home-muted + chevron-down11 home-muted。
- 值 chip（agentConfigButton）：`internal/app/agentview.go:213-245`；ButtonBase、h24、Padding(0,8)、Gap5、r7、Chip 底、hover ChipHover；icon12 Muted + 字 11.5 Ink（maxw150）+ chevron-down10 Faint。
- approval chip（agentPermissionButton）：`internal/app/agentcomposer.go:107-172`；同上，lock12，label maxw140，默认「逐次确认」/「自动允许」。
- faceTab：`internal/app/dock.go:123-150`（dockFaceName :23-39、dockFaceIcon :42-58）。ui.Button(c,"") 继承 styleButton：Padding(2,7)、h24、r6，off=Surface 底 + 1px Separator 边 + hover ChipHover，on=Chip 底（边框仍在）；内 Row Gap4：icon12 + 字 11，on Ink / off Muted。注意：笔记只写了字色，off 态的 Surface 底与 Separator 边来自 styleButton 继承，已按源码补齐。

手写 1:1 复刻自上述路径，非自动同步。

## 对比度说明（保留源码原值）

Muted #777777 / Surface #ffffff ≈ 4.48:1、Faint #a0a0a0 / Surface ≈ 2.61:1（light 主题，低于 4.5:1，按源码保留）。

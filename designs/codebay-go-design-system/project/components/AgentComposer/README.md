Agent 输入卡：hairline 边无填充卡、配置 chip 行、上下文用量、状态 chip、停止/发送按钮与卡内斜杠菜单的手写 1:1 预览。

## 使用指南

消费者需要提供：草稿文本、附件列表、agent 配置（model/thought_level/permission 的当前值与选项）、上下文用量（size/cost）、会话状态（running/needsInput/ready/failed/closed）、agent 命令列表（斜杠菜单）。

- 卡片：max-width 860px（`--agent-column-width`），pad 10px 12px，r12，border 1 `--hairline`，**无底色**（源码注释「Flat like the empty page」）；文件拖入时边框变 `--brand`。
- 输入区：TextArea 1–8 行，13px，占位「给 Agent 发消息，/ 调用命令…」，占位色 `--faint`。
- chip 行（gap6）：附件按钮 28×28 r8（plus 15 Muted，hover `--hover`）→ model chip（cpu）→ 思考强度 chip（sparkles）→ 权限 chip（lock）→ 弹性空隙 → 用量 10.5px Faint → 状态 chip → 停止或发送。
- 配置 chip：h24 r7 pad 0 8px gap5 `--chip` 底 hover `--chip-hover`；图标 12 Muted ＋ 标签 11.5 Ink（model maxw150 / 权限 maxw140）＋ chevron-down 10 Faint。权限默认「逐次确认」，autoApprove 时「自动允许」。
- 状态 chip：h24 r7 `--chip` 底，6px 圆点（running/starting=brand、needsInput=amber、ready=green、failed=red）＋ 10.5px Muted 文案（needsInput＝「等待你的确认」）。
- 停止：30×30 r15 `--red` 底＋白色 10×10 r2 方块；发送：30×30 r15，空草稿＝`--chip` 底＋Faint arrow-up 15，有草稿＝`--brand` 底＋白色 arrow-up 15。
- 斜杠菜单：草稿以 / 开头且命令匹配时，出现在**卡片内部、输入框上方**；Raised 底 r8 border 1 Hairline pad4 gap2；行 pad 4px 6px r6 gap8 hover `--hover`；「/命令」12px Ink ＋ 描述 11px Faint；最多 8 条。
- 附件 chip：h26 r7 pad 0 7px gap5 `--chip` 底 hover ChipHover；note 12 Faint ＋ 文件名 10.5 Muted maxw150 ＋ 移除按钮 14×14 r7（x 9 Faint，hover `--hover`）。

## 源路径

- internal/app/agentcomposer.go:17-102（卡片与 chip 行、停止/发送）、:107-172（权限按钮）、:175-217（附件行）、:220-258（斜杠菜单）、:260-275（附件按钮）
- internal/app/agentview.go:29-35（agentChipH 24 / agentChipRadius 7 / agentChipFont 11.5 / agentBodyFont 13）、:191-209（状态 chip）、:213-245（配置 chip）、:262-272（kTokens：≥1000 → %.1fk）
- 演示数据来自 internal/app/agentrender.go:13-84（DeepSeek Chat / 高 / 逐次确认 / 18.4k / 131.1k / 等待你的确认；命令 /compact 压缩上下文、/review 审查改动）。

手写 1:1 复刻自 internal/app/agentcomposer.go，非自动同步。

## 对比度说明（保留源码原值）

faint #a0a0a0/白 2.61（占位符、用量、描述）、muted #777777/白 4.48（状态文案）低于 4.5:1，按源码保留；深色主题达标。
